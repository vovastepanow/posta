package posta

import (
	"context"
	"testing"
	"time"

	"posta/internal/jx"
)

func TestAutopilotNativeYouTubeSearchOnlyMainResults(t *testing.T) {
	page := `<html><script>var ytInitialData = {
		"contents":{"twoColumnSearchResultsRenderer":{
			"primaryContents":{"sectionListRenderer":{"contents":[
				{"itemSectionRenderer":{"contents":[
					{"videoRenderer":{"videoId":"abcdefghijk","ownerText":{"runs":[{"navigationEndpoint":{"browseEndpoint":{"browseId":"UCabcdefghijklmnopqrstuv"}}}]}}},
					{"channelRenderer":{"channelId":"UCabcdefghijklmnopqrstuv"}},
					{"channelRenderer":{"channelId":"UCABCDEFGHIJKLMNOPQRSTUV"}},
					{"videoRenderer":{"videoId":"invalid","ownerText":{"runs":[{"navigationEndpoint":{"browseEndpoint":{"browseId":"UC1111111111111111111111"}}}]}}},
					{"promotedSparklesWebRenderer":{"channelRenderer":{"channelId":"UC2222222222222222222222"}}},
					{"videoRenderer":{"videoId":"abcdefghijk","ownerText":{"runs":[{"navigationEndpoint":{"browseEndpoint":{"browseId":"UC3333333333333333333333"}}},{"text":"second author"}]}}}
				]}}
			]}},
			"secondaryContents":{"channelRenderer":{"channelId":"UC4444444444444444444444"}}
		}}
	};</script></html>`
	r := FetchResultURL{URL: "https://www.youtube.com/results?search_query=astronomy", FetchResult: FetchResult{OK: true, Bytes: []byte(page)}}
	got, err := autopilotYouTubeSearchCandidates(r)
	if err != nil || len(got) != 2 {
		t.Fatalf("search results: %+v %v", got, err)
	}
	for i, id := range []string{"UCabcdefghijklmnopqrstuv", "UCABCDEFGHIJKLMNOPQRSTUV"} {
		if got[i].ID != YouTubeChannelFeedURL(id) {
			t.Fatalf("wrong canonical channel %q", got[i].ID)
		}
	}
	r.URL = "https://consent.youtube.com/results"
	if _, err := autopilotYouTubeSearchCandidates(r); err == nil {
		t.Fatal("consent page was accepted")
	}
	r.URL = "https://www.youtube.com/results"
	r.Bytes = []byte(`<script>var ytInitialData = {"contents":{}};</script>`)
	if _, err := autopilotYouTubeSearchCandidates(r); err == nil {
		t.Fatal("unknown search layout was treated as an empty result")
	}
}

func TestAutopilotNativeYouTubeSearchHonorsRateLimit(t *testing.T) {
	autopilotNativeYouTubePause.Lock()
	old := autopilotNativeYouTubePause.until
	autopilotNativeYouTubePause.until = time.Time{}
	autopilotNativeYouTubePause.Unlock()
	t.Cleanup(func() {
		autopilotNativeYouTubePause.Lock()
		autopilotNativeYouTubePause.until = old
		autopilotNativeYouTubePause.Unlock()
	})
	u := (&App{}).User(context.Background(), "", nil)
	calls := 0
	fetch := func(string, int64, time.Duration, string) FetchResultURL {
		calls++
		return FetchResultURL{FetchResult: FetchResult{Status: 429, RetryAfter: "7200"}}
	}
	if _, err := u.autopilotNativeYouTubeSearchWith("cats", fetch); err == nil {
		t.Fatal("rate limit treated as a successful search")
	}
	if _, err := u.autopilotNativeYouTubeSearchWith("photography", fetch); err == nil || calls != 1 {
		t.Fatalf("rate-limit cooldown not enforced: calls=%d err=%v", calls, err)
	}
}

func TestAutopilotNativeYouTubeRanksIndependentMatchingVideos(t *testing.T) {
	page := `<script>var ytInitialData = {"contents":{"twoColumnSearchResultsRenderer":{"primaryContents":{"sectionListRenderer":{"contents":[{"itemSectionRenderer":{"contents":[
		{"videoRenderer":{"videoId":"aaaaaaaaaaa","title":{"runs":[{"text":"A day in my life"}]},"ownerText":{"runs":[{"text":"Daily life","navigationEndpoint":{"browseEndpoint":{"browseId":"UCabcdefghijklmnopqrstuv"}}}]}}},
		{"videoRenderer":{"videoId":"bbbbbbbbbbb","title":{"runs":[{"text":"Astrophotography tutorials"}]},"ownerText":{"runs":[{"text":"Sky studio","navigationEndpoint":{"browseEndpoint":{"browseId":"UCABCDEFGHIJKLMNOPQRSTUV"}}}]}}},
		{"videoRenderer":{"videoId":"bbbbbbbbbbb","title":{"runs":[{"text":"Astrophotography tutorials"}]},"ownerText":{"runs":[{"text":"Sky studio","navigationEndpoint":{"browseEndpoint":{"browseId":"UCABCDEFGHIJKLMNOPQRSTUV"}}}]}}},
		{"videoRenderer":{"videoId":"ccccccccccc","title":{"runs":[{"text":"Astrophotography tutorials for beginners"}]},"ownerText":{"runs":[{"text":"Sky studio","navigationEndpoint":{"browseEndpoint":{"browseId":"UCABCDEFGHIJKLMNOPQRSTUV"}}}]}}}
	]}}]}}}}};</script>`
	r := FetchResultURL{URL: "https://www.youtube.com/results?search_query=astrophotography+tutorials", FetchResult: FetchResult{OK: true, Bytes: []byte(page)}}
	got, err := autopilotYouTubeSearchCandidates(r)
	if err != nil || len(got) != 2 || got[0].ID != YouTubeChannelFeedURL("UCABCDEFGHIJKLMNOPQRSTUV") {
		t.Fatalf("ranked candidates: %+v %v", got, err)
	}
	if jx.Int(got[0].Info, "matching_videos") != 2 || jx.Str(got[0].Info, "title") != "Sky studio" {
		t.Fatalf("repeated video inflated evidence or owner lost: %+v", got[0].Info)
	}
}

func TestAutopilotYouTubeRecentPublication(t *testing.T) {
	for _, v := range []string{"2 дня назад", "1 день назад", "12 часов назад", "20 минут назад", "4 недели назад", "1 месяц назад"} {
		if !autopilotYouTubeRecentPublication(v) {
			t.Errorf("Russian recent upload lost ranking signal: %s", v)
		}
	}
	for _, v := range []string{"2 года назад", "5 недель назад", "2 месяца назад", "Прямой эфир"} {
		if autopilotYouTubeRecentPublication(v) {
			t.Errorf("old Russian upload treated as recent: %s", v)
		}
	}

	for _, v := range []string{"2 days ago", "3 weeks ago", "Streamed 1 month ago", "5 hours ago"} {
		if !autopilotYouTubeRecentPublication(v) {
			t.Errorf("recent publication not recognized: %q", v)
		}
	}
	for _, v := range []string{"2 years ago", "5 weeks ago", "2 months ago", "Live now", "", "-2 days ago"} {
		if autopilotYouTubeRecentPublication(v) {
			t.Errorf("old or unknown publication assigned a freshness bonus: %q", v)
		}
	}
}

func TestAutopilotYouTubeRecentRussianUploadsOutrankOldHits(t *testing.T) {
	page := `<script>var ytInitialData = {"contents":{"twoColumnSearchResultsRenderer":{"primaryContents":{"sectionListRenderer":{"contents":[{"itemSectionRenderer":{"contents":[
 {"videoRenderer":{"videoId":"aaaaaaaaaaa","title":{"simpleText":"тренировка дома"},"publishedTimeText":{"simpleText":"3 года назад"},"ownerText":{"runs":[{"text":"Old channel","navigationEndpoint":{"browseEndpoint":{"browseId":"UCABCDEFGHIJKLMNOPQRSTUV"}}}]}}},
 {"videoRenderer":{"videoId":"bbbbbbbbbbb","title":{"simpleText":"тренировка дома"},"publishedTimeText":{"simpleText":"2 года назад"},"ownerText":{"runs":[{"text":"Old channel","navigationEndpoint":{"browseEndpoint":{"browseId":"UCABCDEFGHIJKLMNOPQRSTUV"}}}]}}},
 {"videoRenderer":{"videoId":"ccccccccccc","title":{"simpleText":"тренировка дома"},"publishedTimeText":{"simpleText":"2 дня назад"},"ownerText":{"runs":[{"text":"Current creator","navigationEndpoint":{"browseEndpoint":{"browseId":"UC1234567890123456789012"}}}]}}}
 ]}}]}}}}};</script>`
	r := FetchResultURL{URL: "https://www.youtube.com/results?search_query=%D1%82%D1%80%D0%B5%D0%BD%D0%B8%D1%80%D0%BE%D0%B2%D0%BA%D0%B0+%D0%B4%D0%BE%D0%BC%D0%B0", FetchResult: FetchResult{OK: true, Bytes: []byte(page)}}
	got, err := autopilotYouTubeSearchCandidates(r)
	if err != nil || len(got) != 2 || got[0].ID != YouTubeChannelFeedURL("UC1234567890123456789012") || jx.Int(got[0].Info, "fresh_matches") != 1 {
		t.Fatalf("current creator lost to historical hits: %+v %v", got, err)
	}
}
