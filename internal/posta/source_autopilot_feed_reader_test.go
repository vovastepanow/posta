package posta

import (
	"testing"
	"time"

	"posta/internal/jx"
)

func TestAutopilotReadRSSUsesBoundedSamePublisherAlternate(t *testing.T) {
	const feed = "https://example.org/news"
	calls := 0
	got, doc := autopilotReadRSSDocument(feed, func(raw string, limit int64, _ time.Duration, _ string) FetchResultURL {
		calls++
		switch calls {
		case 1:
			if raw != feed || limit != rssMaxBytes {
				t.Fatal("unexpected initial fetch")
			}
			return FetchResultURL{URL: raw, FetchResult: FetchResult{Status: 200, TooBig: true}}
		case 2:
			if raw != feed || limit != 5<<20 {
				t.Fatal("wrong size fallback")
			}
			return FetchResultURL{URL: raw, FetchResult: FetchResult{OK: true, Bytes: []byte(`<link rel="alternate" type="application/rss+xml" href="https://evil.example/feed"><link rel="alternate" type="application/atom+xml" href="/atom.xml">`)}}
		case 3:
			if raw != "https://example.org/atom.xml" {
				t.Fatalf("incorrect alternate %q", raw)
			}
			return FetchResultURL{URL: raw, FetchResult: FetchResult{OK: true, Bytes: []byte(`<feed xmlns="http://www.w3.org/2005/Atom"><title>Example</title></feed>`)}}
		default:
			t.Fatal("unbounded requests")
			return FetchResultURL{}
		}
	})
	if !got.OK || calls != 3 || !rssIsFeed(doc) || doc.kid("title").text() != "Example" {
		t.Fatalf("alternate not recovered: %+v, calls=%d", got, calls)
	}
}

func TestAutopilotReadRSSDoesNotRetryRestrictedAccess(t *testing.T) {
	calls := 0
	r := autopilotReadRSS("https://example.org/feed", func(raw string, _ int64, _ time.Duration, _ string) FetchResultURL {
		calls++
		return FetchResultURL{URL: raw, FetchResult: FetchResult{Status: 403}}
	})
	if calls != 1 || autopilotFeedReadReason(r) != "feed_access_restricted" {
		t.Fatalf("restricted request retried or misclassified: %+v, calls=%d", r, calls)
	}
}

func TestRSSLoadDecodesDeclaredWindows1251(t *testing.T) {
	body := append([]byte(`<?xml version="1.0" encoding="windows-1251"?><rss><channel><title>`), 0xcf, 0xf0, 0xe8, 0xe2, 0xe5, 0xf2)
	body = append(body, []byte(`</title></channel></rss>`)...)
	doc := rssLoad(body)
	if !rssIsFeed(doc) || doc.kid("channel").kid("title").text() != "Привет" {
		t.Fatalf("legacy feed not decoded: %+v", doc)
	}
}

func TestAutopilotParseReviewListingKeepsFailuresIndependent(t *testing.T) {
	const feed = "https://example.org/feed"
	listing := func(body string) FetchResultURL {
		return FetchResultURL{URL: feed, FetchResult: FetchResult{OK: true, Bytes: []byte(body)}}
	}
	if _, reason := autopilotParseReviewListing(PlatformTikTok, "example", "tiktok:example", listing("{")); reason != "feed_parse_failed" {
		t.Fatalf("malformed JSON: %q", reason)
	}
	if _, reason := autopilotParseReviewListing(PlatformRSS, feed, feed, listing("<html><body>not a feed</body></html>")); reason != "unrecognized_feed" {
		t.Fatalf("unrecognized listing: %q", reason)
	}
	if posts, reason := autopilotParseReviewListing(PlatformTikTok, "example", "tiktok:example", listing(`[{"text":"example"}]`)); reason != "" || len(posts) != 1 || posts[0]["text"] != "example" {
		t.Fatalf("valid JSON listing: %v, %q", posts, reason)
	}
	if posts, reason := autopilotParseReviewListing(PlatformRSS, feed, feed, listing(`<feed xmlns="http://www.w3.org/2005/Atom"><title>Example</title></feed>`)); reason != "" || len(posts) != 0 {
		t.Fatalf("valid empty feed: %v, %q", posts, reason)
	}
}

func TestAutopilotRSSRejectsForeignRedirectBeforeReview(t *testing.T) {
	const feed = "https://example.org/news"
	body := []byte(`<rss><channel><title>Foreign source</title><item><title>A publication</title></item></channel></rss>`)
	for _, final := range []string{"https://foreign.example/feed", "http://example.org/feed", "https://example.org:8080/feed", "https://user@example.org/feed"} {
		res := FetchResultURL{URL:final, FetchResult:FetchResult{OK:true,Status:200,Bytes:body}}
		got, doc := autopilotReadRSSDocument(feed, func(string,int64,time.Duration,string) FetchResultURL{return res})
		if got.OK || doc!=nil {
			t.Fatalf("unverified redirect accepted: %s", final)
		}
		if posts,reason:=autopilotParseReviewListing(PlatformRSS,feed,feed,res);len(posts)!=0 || reason!="feed_identity_unverified" {
			t.Fatalf("review accepted foreign response: %s %v %s",final,posts,reason)
		}
	}
	if !autopilotRSSReadMatchesSource(feed,"https://www.example.org/new-feed") {
		t.Fatal("same-publisher migration rejected")
	}
	first:=YouTubeChannelFeedURL("UCabcdefghijklmnopqrstuv")
	second:=YouTubeChannelFeedURL("UCbcdefghijklmnopqrstuvw")
	if !autopilotRSSReadMatchesSource(first,first) || autopilotRSSReadMatchesSource(first,second) {
		t.Fatal("YouTube channel identity not enforced")
	}
}

func TestAutopilotYouTubeListingChecksPayloadOwner(t *testing.T) {
	const owner = "UCAbCdEfghijklmnopqrstuv"
	const foreign = "UCabcdefghijklmnopqrstuv"
	feed := YouTubeChannelFeedURL(owner)
	entry := func(channel string) string {
		return "<entry><yt:channelId>" + channel + "</yt:channelId><yt:videoId>abcdefghijk</yt:videoId><title>Video</title><link rel=\"alternate\" href=\"https://www.youtube.com/watch?v=abcdefghijk\"/></entry>"
	}
	for _, tc := range []struct {
		name, root, entries string
		want bool
	}{
		{"matching", owner, entry(owner), true},
		{"short root ID", owner[2:], entry(owner), true},
		{"foreign root", foreign, entry(owner), false},
		{"foreign entry", owner, entry(foreign), false},
		{"mixed entries", owner, entry(owner)+entry(foreign), false},
		{"missing entry identity", owner, entry(""), false},
		{"missing root", "", entry(owner), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := "<feed xmlns=\"http://www.w3.org/2005/Atom\" xmlns:yt=\"http://www.youtube.com/xml/schemas/2015\"><yt:channelId>" + tc.root + "</yt:channelId>" + tc.entries + "</feed>"
			res := FetchResultURL{URL: feed, FetchResult: FetchResult{OK: true, Status: 200, Bytes: []byte(body)}}
			got, _ := autopilotReadRSSDocument(feed, func(string, int64, time.Duration, string) FetchResultURL { return res })
			if got.OK != tc.want {
				t.Fatalf("read identity: %v want %v", got.OK, tc.want)
			}
			posts, reason := autopilotParseReviewListing(PlatformRSS, feed, feed, res)
			if tc.want && (reason != "" || len(posts) != 1) || !tc.want && (reason != "feed_identity_unverified" || len(posts) != 0) {
				t.Fatalf("review: posts=%v reason=%s", posts, reason)
			}
		})
	}
}

func TestAutopilotNativeListingRequiresExactPublisherEndpoint(t *testing.T) {
	for _, tc := range []struct {
		feed, final string
		want bool
	}{
		{osnovaTimelineURL("vc.ru", 123), osnovaTimelineURL("vc.ru", 123), true},
		{osnovaTimelineURL("vc.ru", 123), osnovaTimelineURL("vc.ru", 456), false},
		{osnovaTimelineURL("vc.ru", 123), osnovaTimelineURL("dtf.ru", 123), false},
		{osnovaTimelineURL("vc.ru", 123), osnovaTimelineURL("vc.ru", 123)+"&token=x", false},
		{"https://rutube.ru/channel/123/", "https://rutube.ru/api/video/person/123/?page=1&format=json", true},
		{"https://rutube.ru/channel/123/", "https://rutube.ru/api/video/person/456/?page=1&format=json", false},
		{"https://rutube.ru/channel/123/", "https://rutube.ru/api/video/person/123/?page=2&format=json", false},
		{"https://rutube.ru/channel/123/", "https://evil.example/api/video/person/123/", false},
		{"https://pikabu.ru/community/cats", "https://pikabu.ru/community/cats/", true},
		{"https://pikabu.ru/community/cats", "https://pikabu.ru/community/dogs", false},
		{"https://pikabu.ru/community/cats", "https://pikabu.ru/", false},
	} {
		if got := autopilotNativeListingMatches(tc.feed, tc.final); got != tc.want {
			t.Errorf("%s -> %s: got %v want %v", tc.feed, tc.final, got, tc.want)
		}
		if !tc.want {
			res := FetchResultURL{URL: tc.final, FetchResult: FetchResult{OK: true, Status: 200, Bytes: []byte("{}")}}
			posts, reason := autopilotParseReviewListing(PlatformRSS, tc.feed, tc.feed, res)
			if len(posts) != 0 || reason != "feed_identity_unverified" {
				t.Fatalf("redirect entered review: %v %q", posts, reason)
			}
		}
	}
}

func TestAutopilotScopedRSSCannotMoveToDifferentPublisherOnSameHost(t *testing.T) {
	for _, tc := range []struct{ feed, foreign string }{
		{"https://lemmy.world/feeds/c/cats.xml", "https://lemmy.world/feeds/c/dogs.xml"},
		{"https://example.social/@alice.rss", "https://example.social/@bob.rss"},
		{"https://bsky.app/profile/did:plc:abcdefghijklmnopqrstuvwx/rss", "https://bsky.app/profile/did:plc:zyxwvutsrqponmlkjihgfedc/rss"},
		{"https://habr.com/ru/rss/hubs/python/articles/all/", "https://habr.com/ru/rss/hubs/java/articles/all/"},
	} {
		if !autopilotRSSReadMatchesSource(tc.feed, tc.feed) || autopilotRSSReadMatchesSource(tc.feed, tc.foreign) {
			t.Fatalf("scoped identity lost: %s -> %s", tc.feed, tc.foreign)
		}
	}
}

func TestEditorialFeedTrackingDoesNotEraseArticleIdentity(t *testing.T) {
	for _,tc:=range []struct{feed,raw,want string}{
		{"https://feeds.bbci.co.uk/news/technology/rss.xml","https://www.bbc.co.uk/news/articles/c123?at_medium=RSS&at_campaign=rss","https://www.bbc.co.uk/news/articles/c123"},
		{"https://feeds.bbci.co.uk/sport/rss.xml","https://www.bbc.co.uk/sport/boxing/articles/c123?at_medium=RSS&at_campaign=rss","https://www.bbc.co.uk/sport/boxing/articles/c123"},
		{"https://habr.com/ru/rss/all/all/","https://habr.com/ru/articles/123/?utm_source=habrahabr&utm_medium=rss&utm_campaign=123","https://habr.com/ru/articles/123/"},
		{"https://dtf.ru/rss","https://dtf.ru/games/123-article?from=rss","https://dtf.ru/games/123-article"},
		{"https://vc.ru/rss","https://vc.ru/marketing/123-article?from=rss","https://vc.ru/marketing/123-article"},
	} {
		post:=jx.M{"article_source":true,"url":tc.raw}
		markAutopilotEditorialListing(tc.feed,tc.feed,[]jx.M{post})
		if jx.Str(post,"url")!=tc.want || !autopilotPostMatchesSource("rss:"+tc.feed,post) {
			t.Fatalf("verified article lost: %v",post)
		}
		for _,suffix:=range []string{"&token=secret","&id=2","&from=private"} {
			raw:=tc.raw+suffix
			p:=jx.M{"article_source":true,"url":raw}
			markAutopilotEditorialListing(tc.feed,tc.feed,[]jx.M{p})
			if jx.Str(p,"url")!=raw || jx.Str(p,"public_rss_listing")!="" {t.Fatal("unverified query normalized")}
		}
	}
	const feed="https://feeds.bbci.co.uk/news/technology/rss.xml"
	for _,raw:=range []string{"https://www.bbc.co.uk.evil.org/news/articles/c123?at_medium=RSS","https://accounts.bbc.co.uk/news/articles/c123?at_medium=RSS","https://www.bbc.co.uk/account?at_medium=RSS"} {
		p:=jx.M{"article_source":true,"url":raw}
		markAutopilotEditorialListing(feed,feed,[]jx.M{p})
		if jx.Str(p,"url")!=raw || jx.Str(p,"public_rss_listing")!="" {t.Fatal("unverified publisher normalized")}
	}
}

func TestBBCSportListingCannotClaimNonSportArticle(t *testing.T) {
	const feed="https://feeds.bbci.co.uk/sport/rss.xml"
	p:=jx.M{"article_source":true,"url":"https://www.bbc.co.uk/news/articles/c123?at_medium=RSS"}
	markAutopilotEditorialListing(feed,feed,[]jx.M{p})
	if jx.Str(p,"public_rss_listing")!="" {t.Fatal("unrelated BBC article attributed to sport feed")}
}

func TestAutopilotLemmyListingRequiresExactCommunityEvidence(t *testing.T) {
	const feed = "https://lemmy.world/feeds/c/cats.xml"
	const community = "https://lemmy.world/c/cats"
	const post = "https://lemmy.world/post/123"
	item := func(link, category, guid string) string {
		return "<item><title>A local community post</title><link>" + link + "</link><guid isPermaLink=\"true\">" + guid + "</guid><category domain=\"" + category + "\">Cats</category><description>Substantive public content</description></item>"
	}
	body := func(root, entries string) []byte {
		return []byte("<rss version=\"2.0\"><channel><title>Cats</title><link>" + root + "</link>" + entries + "</channel></rss>")
	}
	for _, tc := range []struct {
		name, root, entries string
		want bool
	}{
		{"verified", community, item(post, community, post), true},
		{"other root", "https://lemmy.world/c/dogs", item(post, community, post), false},
		{"other category", community, item(post, "https://lemmy.world/c/dogs", post), false},
		{"foreign category", community, item(post, "https://other.example/c/cats", post), false},
		{"foreign link", community, item("https://other.example/post/123", community, "https://other.example/post/123"), false},
		{"nonpost link", community, item("https://lemmy.world/c/dogs", community, "https://lemmy.world/c/dogs"), false},
		{"different guid", community, item(post, community, "https://lemmy.world/post/124"), false},
		{"conflicting duplicate", community, item(post, community, post)+item(post, "https://lemmy.world/c/dogs", post), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := FetchResultURL{URL: feed, FetchResult: FetchResult{OK: true, Status: 200, Bytes: body(tc.root, tc.entries)}}
			posts, reason := autopilotParseReviewListing(PlatformRSS, feed, feed, res)
			if reason != "" || len(posts) == 0 {
				t.Fatalf("unexpected parsing failure: %s %v", reason, posts)
			}
			for _, p := range posts {
				if got := autopilotPostMatchesSource("rss:"+feed, p); got != tc.want {
					t.Fatalf("matched=%v want=%v post=%v", got, tc.want, p)
				}
				if autopilotPostMatchesSource("rss:https://lemmy.world/feeds/c/dogs.xml", p) {
					t.Fatal("foreign community admitted")
				}
			}
			raw, err := RSSParse(res.Bytes, 20, "", feed, true, true, 0)
			if err != nil || len(raw) == 0 || jx.Str(raw[0], "public_lemmy_listing") != "" || PostSearchAuthor(raw[0]) != nil {
				t.Fatalf("raw parser acquired provenance: %v %v", raw, err)
			}
		})
	}
}
