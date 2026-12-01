package posta

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestAutopilotBraveCooldownAvoidsNetwork(t *testing.T) {
	bravePause.Lock()
	old := bravePause.until
	bravePause.until = time.Now().Add(time.Hour)
	bravePause.Unlock()
	t.Cleanup(func() { bravePause.Lock(); bravePause.until = old; bravePause.Unlock() })
	ctx := contextWithAutopilotLease(context.Background(), &autopilotJob{Scope: autopilotAutoScope})
	calls := 0
	ctx = context.WithValue(ctx, autopilotNetworkGateKey{}, func(context.Context) error { calls++; return errors.New("unexpected fetch") })
	u := (&App{}).User(ctx, "", nil)
	r := u.autopilotBraveSearch("site:youtube.com science")
	if r.Status != 429 || calls != 0 {
		t.Fatalf("status=%d requests=%d", r.Status, calls)
	}
}

func TestAutopilotBraveRateLimitHonorsRetryAfter(t *testing.T) {
	bravePause.Lock()
	old := bravePause.until
	bravePause.until = time.Time{}
	bravePause.Unlock()
	t.Cleanup(func() { bravePause.Lock(); bravePause.until = old; bravePause.Unlock() })
	u := (&App{}).User(context.Background(), "", nil)
	calls := 0
	fetch := func(string, int64, time.Duration, string) FetchResultURL {
		calls++
		return FetchResultURL{FetchResult: FetchResult{Status: 429, RetryAfter: "172800"}}
	}
	start := time.Now()
	u.autopilotBraveSearchWith("site:youtube.com cats", fetch)
	bravePause.Lock()
	until := bravePause.until
	bravePause.Unlock()
	if until.Before(start.Add(48 * time.Hour)) {
		t.Fatalf("Retry-After ignored: %v", until)
	}
	u.autopilotBraveSearchWith("site:vk.com cats", fetch)
	if calls != 1 {
		t.Fatalf("cooldown made %d requests", calls)
	}
}

func TestAutopilotBraveRetryDelay(t *testing.T) {
	at := time.Unix(1800000000, 0).UTC()
	if got := autopilotBraveRetryAt(at, ""); !got.Equal(at.Add(34 * time.Minute)) {
		t.Fatalf("default cooldown: %v", got)
	}
	until := at.Add(2 * time.Hour)
	if got := autopilotBraveRetryAt(at, until.Format(http.TimeFormat)); got.Before(until) {
		t.Fatalf("date Retry-After ignored: %v", got)
	}
}

func TestAutopilotSearchLinksUseActualPlatformDestinations(t *testing.T) {
	page := `<html>
<script>const data = "https://t.me/scriptnoise";</script>
<!-- https://t.me/commentnoise -->
<p>https://t.me/snippetnoise</p>
<a href="https://evil.example/t.me/pathnoise">Fake path</a>
<a href="https://search.brave.com/redirect?u=https://t.me/querynoise">Tracker</a>
<a href="https://t.me.evil.example/fakechannel">Fake host</a>
<a href="https://t.me/s/garden_digest/123">Real post</a>
<a href="https://telegram.me/garden_digest">Same publisher</a>
<a href="https://t.me/garden_digest/invalid">Invalid post path</a>
<a href="https://vk.com/wall-123_456">Real community post</a>
<a href="https://vk.com/wall123_456">Personal wall</a>
<a href="https://vk.com/video-123_456">Video route</a>
<a href="https://vk.com/videomaker">Real publisher</a>
<a href="https://www.youtube.com/channel/UCabcdefghijklmnopqrstuv/videos">Real channel</a>
<a href="https://www.youtube.com/channel/UCA bcdefghijklmnopqrstuv">Broken channel</a>
<a href="https://www.youtube.com/@garden_creator">Handle</a>
<a href="https://www.youtube.com/watch?v=123&other=https://youtube.com/channel/UCabcdefghijklmnopqrstuv">Not a channel result</a>
<a href="https://www.tiktok.com/@gardencreator">Real TikTok account</a>
</html>`
	r := FetchResultURL{URL: "https://search.brave.com/search", FetchResult: FetchResult{OK: true, Bytes: []byte(page)}}
	for _, tc := range []struct {
		platform string
		want     []string
	}{
		{PlatformTelegram, []string{"garden_digest"}},
		{PlatformVK, []string{"club123", "videomaker"}},
		{PlatformRSS, []string{YouTubeChannelFeedURL("UCabcdefghijklmnopqrstuv"), "https://www.youtube.com/@garden_creator"}},
		{PlatformTikTok, []string{"gardencreator"}},
	} {
		got := autopilotSearchLinkedCandidates(r, tc.platform)
		if len(got) != len(tc.want) {
			t.Fatalf("%s: got %+v, want %v", tc.platform, got, tc.want)
		}
		for i, c := range got {
			if c.ID != tc.want[i] {
				t.Fatalf("%s: got %q, want %q", tc.platform, c.ID, tc.want[i])
			}
		}
	}
	r.URL = "https://evil.example/search"
	if got := autopilotSearchLinkedCandidates(r, PlatformTelegram); len(got) != 0 {
		t.Fatal("untrusted search response accepted")
	}
}

func TestAutopilotSearchLinksPreserveValidatedBingFallback(t *testing.T) {
	r := FetchResultURL{URL: "https://www.bing.com/search", FetchResult: FetchResult{OK: true,
		Bytes: []byte("https://www.tiktok.com/@cats/video/123456789\nhttps://www.tiktok.com/@cats\nhttps://evil.example/@unrelated")}}
	got := autopilotSearchLinkedCandidates(r, PlatformTikTok)
	if len(got) != 1 || got[0].ID != "cats" {
		t.Fatalf("Bing fallback lost or polluted: %+v", got)
	}
}

func TestAutopilotPublisherSearchUsesBingWhenBraveUnavailable(t *testing.T) {
	brave := func(string) FetchResultURL {
		return FetchResultURL{FetchResult: FetchResult{Status: 429}}
	}
	calls := 0
	bing := func(raw string, limit int64, _ time.Duration, _ string) FetchResultURL {
		calls++
		if !strings.HasPrefix(raw, "https://www.bing.com/search?") || limit != rssMaxBytes {
			t.Fatal("unbounded or untrusted fallback")
		}
		body := `<rss><channel>
<item><link>https://t.me/s/camera_digest/123</link></item>
<item><link>https://t.me.evil.example/fakechannel</link></item>
<item><link>https://example.org/unrelated</link></item>
<item><link>https://www.youtube.com/channel/UCabcdefghijklmnopqrstuv</link></item>
</channel></rss>`
		return FetchResultURL{URL: raw, FetchResult: FetchResult{OK: true, Bytes: []byte(body)}}
	}
	for _, tc := range []struct{ platform, want string }{
		{PlatformTelegram, "camera_digest"},
		{PlatformRSS, YouTubeChannelFeedURL("UCabcdefghijklmnopqrstuv")},
	} {
		got := autopilotPublisherSearchWith("camera lenses", tc.platform, brave, bing)
		candidates := autopilotSearchLinkedCandidates(got, tc.platform)
		if !autopilotPublisherSearchResponseValid(got) || len(candidates) != 1 || candidates[0].ID != tc.want {
			t.Fatalf("fallback lost real result or accepted unrelated host: %+v", candidates)
		}
	}
	if calls != 2 {
		t.Fatalf("fallback calls=%d", calls)
	}
	healthy := func(string) FetchResultURL {
		return FetchResultURL{URL: "https://search.brave.com/search", FetchResult: FetchResult{
			OK: true, Bytes: []byte(`<a href="https://t.me/camera_digest">Camera tutorials</a>`),
		}}
	}
	autopilotPublisherSearchWith("camera lenses", PlatformTelegram, healthy, bing)
	if calls != 2 {
		t.Fatal("healthy primary search caused an extra fallback request")
	}
}

func TestAutopilotPublisherSearchBingHTMLFallback(t *testing.T) {
	brave := func(string) FetchResultURL {
		return FetchResultURL{FetchResult: FetchResult{Status: 429}}
	}
	calls := 0
	bing := func(raw string, _ int64, _ time.Duration, _ string) FetchResultURL {
		calls++
		body := `<rss><channel><item><link>https://example.org/unrelated</link></item></channel></rss>`
		if !strings.Contains(raw, "format=rss") {
			body = `<html><body>
<a href="https://t.me/navigation_noise">Navigation</a>
<ul><li class="b_algo"><h2><a href="https://t.me/s/real_channel/12">Real channel</a></h2>
<a href="https://t.me/snippet_noise">Not a result title</a></li>
<li class="b_ad"><h2><a href="https://t.me/advert_noise">Ad</a></h2></li>
<li class="b_algo"><h2><a href="https://t.me.evil.org/fake_channel">Fake</a></h2></li></ul>
</body></html>`
		}
		return FetchResultURL{URL: raw, FetchResult: FetchResult{OK: true, Status: 200, Bytes: []byte(body)}}
	}
	result := autopilotPublisherSearchWith("camera lenses", PlatformTelegram, brave, bing)
	got := autopilotSearchLinkedCandidates(result, PlatformTelegram)
	if calls != 2 || !autopilotPublisherSearchResponseValid(result) || len(got) != 1 || got[0].ID != "real_channel" {
		t.Fatalf("fallback calls=%d candidates=%+v", calls, got)
	}
	calls = 0
	blocked := func(raw string, _ int64, _ time.Duration, _ string) FetchResultURL {
		calls++
		return FetchResultURL{URL: raw, FetchResult: FetchResult{Status: 429}}
	}
	autopilotPublisherSearchWith("camera lenses", PlatformTelegram, brave, blocked)
	if calls != 1 {
		t.Fatal("blocked provider retried")
	}
}

func TestAutopilotPublisherSearchStatusDistinguishesOffsiteResults(t *testing.T) {
	for _, tc := range []struct{ body, want string }{
		{`<rss><channel><item><link>https://example.org/cats</link></item></channel></rss>`, "unavailable"},
		{`<rss><channel></channel></rss>`, "empty"},
		{`<rss><channel><item><link>https://t.me/real_channel</link></item></channel></rss>`, "ok"},
		{`<html><li class="b_algo"><h2><a href="https://example.org/cats">Cats</a></h2></li></html>`, "unavailable"},
	} {
		r := FetchResultURL{URL: "https://www.bing.com/search", FetchResult: FetchResult{OK: true, Status: 200, Bytes: []byte(tc.body)}}
		if got := autopilotPublisherSearchStatus(r, PlatformTelegram); got != tc.want {
			t.Fatalf("status=%s want=%s body=%s", got, tc.want, tc.body)
		}
	}
}

func TestAutopilotPublisherSearchDoesNotLearnFromUnknownBravePage(t *testing.T) {
	primary := FetchResultURL{URL: "https://search.brave.com/search", FetchResult: FetchResult{OK: true, Status: 200, Bytes: []byte("<html>Consent required</html>")}}
	if got := autopilotPublisherSearchStatus(primary, PlatformTelegram); got != "unavailable" {
		t.Fatalf("unknown markup treated as %s", got)
	}
	if autopilotPublisherSearchResponseValid(primary) {
		t.Fatal("unknown consent page counted as recognized provider response")
	}
	primary.Bytes = []byte("<html>No results found for your query</html>")
	if got := autopilotPublisherSearchStatus(primary, PlatformTelegram); got != "empty" {
		t.Fatalf("explicit empty result treated as %s", got)
	}
	primary.Bytes = []byte("<html>Search temporarily unavailable</html>")
	bing := func(raw string, _ int64, _ time.Duration, _ string) FetchResultURL {
		return FetchResultURL{URL: raw, FetchResult: FetchResult{OK: true, Status: 200, Bytes: []byte("<rss><channel><item><link>https://example.org/cats</link></item></channel></rss>")}}
	}
	got := autopilotPublisherSearchWith("site:t.me cats", PlatformTelegram, func(string) FetchResultURL { return primary }, bing)
	if autopilotPublisherSearchStatus(got, PlatformTelegram) != "unavailable" || !strings.Contains(got.URL, "bing.com") {
		t.Fatal("site filter failure masked by unknown primary document")
	}
}

func TestAutopilotSearchDocumentRejectsInvalidResponses(t *testing.T) {
	body := []byte(`<a href="https://t.me/real_channel">Real channel</a>`)
	for _, tc := range []struct {
		url    string
		status int
		body   []byte
	}{
		{"https://search.brave.com/search", 206, body},
		{"https://search.brave.com/other", 200, body},
		{"https://search.brave.com/search", 200, append([]byte("challenge_required "), body...)},
	} {
		r := FetchResultURL{URL: tc.url, FetchResult: FetchResult{OK: true, Status: tc.status, Bytes: tc.body}}
		candidates, status := autopilotReadSearchDocument(r, PlatformTelegram).assess(PlatformTelegram)
		if status != "unavailable" || len(candidates) != 0 || len(autopilotSearchLinkedCandidates(r, PlatformTelegram)) != 0 {
			t.Fatalf("invalid response accepted: %s %d %v %s", tc.url, tc.status, candidates, status)
		}
	}
}

func TestBraveSearchIgnoresCaptchaTextButRejectsChallengeElements(t *testing.T) {
	url := "https://search.brave.com/search?q=cat"
	for _, tc := range []struct {
		name, body, status string
	}{
		{"translation script", `<script>window.labels={"switch to traditional captcha":"captcha"}</script><a href="https://t.me/cat_channel">Cats</a>`, "ok"},
		{"result text", `<a href="https://t.me/cat_channel">A post about captcha</a>`, "ok"},
		{"captcha form", `<form action="/captcha"><a href="https://t.me/cat_channel">Cats</a></form>`, "unavailable"},
		{"challenge container", `<div id="captcha-challenge"></div><a href="https://t.me/cat_channel">Cats</a>`, "unavailable"},
		{"challenge iframe", `<iframe src="https://example.org/captcha"></iframe><a href="https://t.me/cat_channel">Cats</a>`, "unavailable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := FetchResultURL{URL: url, FetchResult: FetchResult{OK: true, Status: 200, Bytes: []byte(tc.body)}}
			if got := autopilotPublisherSearchStatus(r, PlatformTelegram); got != tc.status {
				t.Fatalf("got %q, want %q", got, tc.status)
			}
		})
	}
}

func TestAutopilotPublisherSearchPrefersConfirmedEmpty(t *testing.T) {
	primary := FetchResultURL{URL: "https://search.brave.com/search", FetchResult: FetchResult{OK: true, Status: 200, Bytes: []byte("No results found for your query")}}
	bing := func(raw string, _ int64, _ time.Duration, _ string) FetchResultURL {
		return FetchResultURL{URL: raw, FetchResult: FetchResult{OK: true, Status: 200, Bytes: []byte("<rss><channel><item><link>https://example.org/cats</link></item></channel></rss>")}}
	}
	got := autopilotPublisherSearchWith("site:t.me cats", PlatformTelegram, func(string) FetchResultURL { return primary }, bing)
	if got.URL != primary.URL || autopilotPublisherSearchStatus(got, PlatformTelegram) != "empty" {
		t.Fatal("confirmed empty result replaced by off-site results")
	}
}

func TestSearchProviderPauseNeverShortens(t *testing.T) {
	u := (&App{}).User(context.Background(), "", nil)
	var first, second searchProviderPause
	later := time.Now().Add(2 * time.Hour)
	first.extend(u, later)
	first.extend(u, later.Add(-time.Hour))
	if got := first.deadline(u); !got.Equal(later) {
		t.Fatalf("cooldown shortened: %v", got)
	}
	if got := second.deadline(u); !got.IsZero() {
		t.Fatalf("independent provider paused: %v", got)
	}
}

// A third provider is consulted only if the existing providers are
// unavailable, never on a valid result or confirmed empty search.
func TestAutopilotDuckDuckGoOrganicFallback(t *testing.T) {
	primary := FetchResultURL{URL: "https://www.bing.com/search", FetchResult: FetchResult{OK: true, Bytes: []byte("<html>Unavailable</html>")}}
	calls := 0
	fallback := func(string) FetchResultURL {
		calls++
		return FetchResultURL{URL: "https://html.duckduckgo.com/html/", FetchResult: FetchResult{OK: true, Status: 200, Bytes: []byte(`<html><body>
<a href="https://t.me/navigation_noise">Navigation</a>
<div class="result"><a class="result__a" href="//duckduckgo.com/l/?uddg=https%3A%2F%2Ft.me%2Fs%2Fgarden_digest%2F123">Real result</a></div>
<div class="result result--ad"><a class="result__a" href="https://t.me/ad_noise">Ad</a></div>
<a class="result__a" href="https://t.me.evil.org/fake_channel">Fake host</a>
</body></html>`)}}
	}
	got := autopilotPublisherSearchLastResort(primary, "site:t.me garden", PlatformTelegram, fallback)
	candidates := autopilotSearchLinkedCandidates(got, PlatformTelegram)
	if calls != 1 || len(candidates) != 1 || candidates[0].ID != "garden_digest" {
		t.Fatalf("fallback calls=%d candidates=%+v", calls, candidates)
	}
	autopilotPublisherSearchLastResort(got, "garden", PlatformTelegram, fallback)
	if calls != 1 {
		t.Fatal("healthy provider caused extra fallback")
	}
	got.Bytes = []byte(`<form action="//duckduckgo.com/anomaly.js"><a class="result__a" href="https://t.me/garden_digest">Noise</a></form>`)
	if autopilotPublisherSearchStatus(got, PlatformTelegram) != "unavailable" {
		t.Fatal("challenge treated as search results")
	}
}

func TestAutopilotSearchPausesOnAccessRestrictionAndDDGChallenge(t *testing.T) {
	u := (&App{}).User(context.Background(), "", nil)
	for _, tc := range []struct {
		name, endpoint string
		status         int
		paused         bool
	}{
		{"brave forbidden", "https://search.brave.com/search?q=cats", 403, true},
		{"bing unauthorized", "https://www.bing.com/search?q=cats", 401, true},
		{"ddg challenge", "https://html.duckduckgo.com/html/?q=cats", 202, true},
		{"bing accepted", "https://www.bing.com/search?q=cats", 202, false},
		{"transient outage", "https://search.brave.com/search?q=cats", 503, false},
		{"success", "https://html.duckduckgo.com/html/?q=cats", 200, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pause := &searchProviderPause{}
			calls := 0
			fetch := func(raw string, _ int64, _ time.Duration, _ string) FetchResultURL {
				calls++
				return FetchResultURL{URL: raw, FetchResult: FetchResult{Status: tc.status, OK: tc.status < 300, RetryAfter: "7200"}}
			}
			start := time.Now()
			u.autopilotSearchFetch(pause, tc.endpoint, 1024, time.Second, BrowserUA, fetch)
			r := u.autopilotSearchFetch(pause, tc.endpoint, 1024, time.Second, BrowserUA, fetch)
			if tc.paused {
				if calls != 1 || r.Error != "search cooldown" || pause.deadline(u).Before(start.Add(2*time.Hour)) {
					t.Fatalf("restriction ignored: calls=%d result=%+v", calls, r)
				}
			} else if calls != 2 {
				t.Fatalf("unrelated response paused provider: calls=%d", calls)
			}
		})
	}
	// A 202 body containing a link still cannot prove a search result.
	r := FetchResultURL{URL: "https://html.duckduckgo.com/html/", FetchResult: FetchResult{
		OK: true, Status: 202, Bytes: []byte(`<a class="result__a" href="https://t.me/real_channel">Result</a>`),
	}}
	if autopilotPublisherSearchStatus(r, PlatformTelegram) != "unavailable" {
		t.Fatal("incomplete search response was treated as evidence")
	}
}
