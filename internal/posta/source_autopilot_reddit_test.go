package posta

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"posta/internal/jx"
)

func TestAutopilotRedditIdentityAndSafety(t *testing.T) {
	feed := "https://www.reddit.com/r/cats/.rss"
	if id, ok := autopilotPublicRSSID(feed); !ok || id != "rss:"+feed {
		t.Fatalf("public Reddit feed rejected: %q %v", id, ok)
	}
	for _, raw := range []string{feed + "?token=secret", "https://www.reddit.com/r/Cats/.rss", "https://www.reddit.com/r/cats/"} {
		if _, ok := autopilotPublicRSSID(raw); ok {
			t.Errorf("unsafe or noncanonical feed accepted: %s", raw)
		}
	}
	if autopilotPublicRedditFeed("https://www.reddit.com.evil.test/r/cats/.rss") {
		t.Fatal("lookalike host accepted as Reddit")
	}
	if sharedSourceEligible(PlatformRSS, map[string]any{"id": feed}) {
		t.Fatal("Reddit must not enter shared cache")
	}
	if !autopilotPinnablePublicRSS(map[string]any{"id": feed}) || autopilotPinnablePublicRSS(map[string]any{"id": feed, "query": "private"}) {
		t.Fatal("public pin validation failed")
	}
	data := []byte(`{"data":{"children":[{"data":{"display_name":"Cats","subreddit_type":"public","over18":false}},{"data":{"display_name":"Adult","subreddit_type":"public","over18":true}},{"data":{"display_name":"Unknown","subreddit_type":"public"}},{"data":{"display_name":"Null","subreddit_type":"public","over18":null}}]}}`)
	clean, err := autopilotRedditSafeListing(data, "over18")
	if err != nil {
		t.Fatal(err)
	}
	got, err := discoveryRedditCommunities(clean)
	if err != nil || len(got) != 1 || got[0].ID != feed {
		t.Fatalf("communities=%v err=%v", got, err)
	}
	if _, err = autopilotRedditSafeListing([]byte(`{"data":{}}`), "over18"); err == nil {
		t.Fatal("malformed listing accepted")
	}
}

func TestAutopilotRedditPostSafetyAndRedirect(t *testing.T) {
	feed := "https://www.reddit.com/r/cats/.rss"
	listingURL := "https://www.reddit.com/r/cats/new.json?limit=25"
	body := strings.Repeat("A sufficiently long public cat post. ", 5)
	item := func(id, flag string) string {
		return fmt.Sprintf(`{"data":{"title":"Cat","selftext":%q,"permalink":"/r/cats/comments/%s/post/","subreddit":"cats","created_utc":%d%s}}`, body, id, time.Now().Unix(), flag)
	}
	data := []byte(`{"data":{"children":[` + item("one", `,"over_18":false`) + `,` + item("two", `,"over_18":true`) + `,` + item("three", "") + `]}}`)
	posts, err := autopilotRedditListing(data, feed, listingURL)
	if err != nil || len(posts) != 1 {
		t.Fatalf("posts=%v err=%v", posts, err)
	}
	if !autopilotPostMatchesSource("rss:"+feed, posts[0]) ||
		len(autopilotSafePostHints("rss:"+feed, posts, time.Now().Unix())) != 1 {
		t.Fatalf("public post not assessable: %v", posts)
	}
	for _, raw := range []string{
		"https://www.reddit.com/r/dogs/comments/one/post/",
		"https://www.reddit.com/r/cats/comments/one/post/comment/",
		"https://www.reddit.com/r/cats/search/",
		"https://www.reddit.com.evil.example/r/cats/comments/one/post/",
	} {
		post := jx.Copy(posts[0])
		post["url"] = raw
		if autopilotPostMatchesSource("rss:"+feed, post) {
			t.Fatalf("foreign or non-post permalink accepted: %s", raw)
		}
	}
	private := jx.Copy(posts[0])
	delete(private, "public_reddit_listing")
	if autopilotPostMatchesSource("rss:"+feed, private) {
		t.Fatal("ordinary authenticated read claimed public provenance")
	}
	if _, err = autopilotRedditListing(data, feed, "https://example.org/r/cats/new.json"); err == nil {
		t.Fatal("unexpected redirect accepted")
	}
}

func TestAutopilotRedditRequiresNetworkBudget(t *testing.T) {
	ctx := contextWithAutopilotLease(context.Background(), &autopilotJob{Scope: autopilotAutoScope})
	calls := 0
	ctx = context.WithValue(ctx, autopilotNetworkGateKey{}, func(context.Context) error { calls++; return errors.New("budget exhausted") })
	u := (&App{}).User(ctx, "", nil)
	status := ""
	u.discoverySearchObservation = func(_, _, value string) { status = value }
	if got := u.autopilotFindReddit("cats"); len(got) != 0 || calls != 1 || status != "unavailable" {
		t.Fatalf("candidates=%v calls=%d status=%q", got, calls, status)
	}
}

func TestAutopilotRedditVideoFallbackIsNotCompleteEvidence(t *testing.T) {
	feed := "https://www.reddit.com/r/cats/.rss"
	final := "https://www.reddit.com/r/cats/new.json"
	for _, tc := range []struct {
		name, media string
	}{
		{"split video", `"secure_media":{"reddit_video":{"fallback_url":"https://v.redd.it/test/DASH_720.mp4"}}`},
		{"missing video", `"is_video":true`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := fmt.Sprintf(`{"data":{"children":[{"data":{"title":"Public video","subreddit":"cats","permalink":"/r/cats/comments/abc/post/","created_utc":%d,"over_18":false,"preview":{"images":[{"source":{"url":"https://preview.redd.it/cover.jpg"}}]},%s}}]}}`, time.Now().Unix(), tc.media)
			posts, err := autopilotRedditListing([]byte(raw), feed, final)
			if err != nil || len(posts) != 1 || !jx.Bool(posts[0], "media_incomplete") || postMediaInventoryComplete(posts[0]) || jx.Bool(posts[0], "text_post") {
				t.Fatalf("partial Reddit video treated as complete: %v %v", posts, err)
			}
		})
	}
}
