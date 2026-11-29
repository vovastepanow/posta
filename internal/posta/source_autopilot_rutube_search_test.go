package posta

import (
	"fmt"
	"testing"
	"time"

	"posta/internal/jx"
)

func TestAutopilotRutubeSearchCandidatesRequirePublicRecentVideos(t *testing.T) {
	at := time.Now()
	stamp := at.In(moscowZone).Format("2006-01-02T15:04:05")
	body := fmt.Sprintf(`{"results":[
		{"id":"111","title":"Astronomy tutorial","video_url":"https://rutube.ru/video/111/","created_ts":%q,"author":{"id":123,"name":"Astro"}},
		{"id":"222","title":"Another tutorial","video_url":"https://rutube.ru/video/222/","created_ts":%q,"author":{"id":123}},
		{"id":"333","title":"Hidden","video_url":"https://rutube.ru/video/333/","created_ts":%q,"is_hidden":true,"author":{"id":456}},
		{"id":"444","title":"Labeled","video_url":"https://rutube.ru/video/444/","created_ts":%q,"is_adult":true,"author":{"id":789}},
		{"id":"555","title":"Invalid origin","video_url":"https://evil.example/video/555/","created_ts":%q,"author":{"id":999}}
	]}`, stamp, stamp, stamp, stamp, stamp)
	r := FetchResultURL{URL: "https://rutube.ru/api/search/video/?query=astronomy", FetchResult: FetchResult{OK: true, Bytes: []byte(body)}}
	got, err := autopilotRutubeSearchCandidates(r, at.Unix())
	if err != nil || len(got) != 1 || got[0].ID != "https://rutube.ru/channel/123/" {
		t.Fatalf("public video source candidates: %+v %v", got, err)
	}
}

func TestAutopilotRutubeDirectoryCanNominateHistoricalPublisher(t *testing.T) {
	at := time.Now()
	recent := at.AddDate(0, -3, 0).Format(time.RFC3339)
	old := at.AddDate(-2, 0, 0).Format(time.RFC3339)
	body := fmt.Sprintf(`{"results":[
		{"id":"4ceb9757e7eec396856b7c7b08b7565a","title":"Astronomy tutorial","publication_ts":%q,"author":{"id":123}},
		{"id":"11111111111111111111111111111111","title":"Old tutorial","publication_ts":%q,"author":{"id":456}}
	]}`, recent, old)
	got, err := autopilotRutubeSearchPage("астрономия", 3, at.Unix(), func(raw string, _ int64, _ time.Duration, _ string) FetchResultURL {
		return FetchResultURL{URL: raw, FetchResult: FetchResult{OK: true, Status: 200, Bytes: []byte(body)}}
	})
	if err != nil || len(got) != 1 || got[0].ID != "https://rutube.ru/channel/123/" {
		t.Fatalf("historical directory leads: %+v %v", got, err)
	}
	posts, err := RutubeParse([]byte(body))
	if err != nil || len(autopilotCandidatesFromPosts(map[string][]jx.M{PlatformRutube: posts}, at.Unix(), 8)) != 0 {
		t.Fatal("historical posts escaped normal freshness gate")
	}
	if got, err := autopilotRutubeSearchPage("astronomy", 3, at.Unix(), func(raw string, _ int64, _ time.Duration, _ string) FetchResultURL {
		return FetchResultURL{URL: "https://rutube.ru/api/search/video/?query=cats&page=3", FetchResult: FetchResult{OK: true, Status: 200, Bytes: []byte(body)}}
	}); err == nil || len(got) != 0 {
		t.Fatalf("redirected query accepted: %+v", got)
	}
}
