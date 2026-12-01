package posta

import (
	"encoding/json"
	"fmt"
	"posta/internal/jx"
	"testing"
	"time"
)

func TestAutopilotTelegramIndexCandidates(t *testing.T) {
	data := []byte(`{"jsonrpc":"2.0","id":1,"result":{"structuredContent":{"results":[
		{"type":"channel","username":"MarketingTips","telegram_url":"https://t.me/MarketingTips","title":"Marketing tips"},
		{"type":"channel","username":"marketingtips","telegram_url":"https://t.me/marketingtips"},
		{"type":"group","username":"SpamGroup","telegram_url":"https://t.me/SpamGroup"},
		{"type":"channel","username":"OtherChannel","telegram_url":"https://t.me/DifferentChannel"},
		{"type":"channel","username":"ForeignChannel","telegram_url":"https://t.me.example/ForeignChannel"},
		{"type":"channel","username":"MarketingBot","telegram_url":"https://t.me/MarketingBot"},
		{"type":"channel","username":"PrivateChannel","telegram_url":"https://t.me/+PrivateChannel"}
	]}}}`)
	got, err := autopilotTelegramIndexCandidates(data)
	if err != nil || len(got) != 1 || got[0].ID != "marketingtips" {
		t.Fatalf("unexpected candidates: %+v, %v", got, err)
	}
	if _, err := autopilotTelegramIndexCandidates([]byte(`{"jsonrpc":"2.0","result":{"isError":true,"structuredContent":{"results":[]}}}`)); err == nil {
		t.Fatal("provider error was interpreted as empty results")
	}
	if _, err := autopilotTelegramIndexCandidates([]byte(`{"jsonrpc":"2.0","result":{"content":[]}}`)); err == nil {
		t.Fatal("unknown response was interpreted as empty results")
	}
}

func TestAutopilotTelegramIndexRanksActiveBeforeStale(t *testing.T) {
	data := []byte(`{"jsonrpc":"2.0","id":1,"result":{"structuredContent":{"results":[
		{"type":"channel","username":"stale_channel","telegram_url":"https://t.me/stale_channel","title":"Astronomy","last_post_at":"2022-01-01T00:00:00","posts_30d":0},
		{"type":"channel","username":"unknown_channel","telegram_url":"https://t.me/unknown_channel","title":"Astronomy"},
		{"type":"channel","username":"active_channel","telegram_url":"https://t.me/active_channel","title":"Astronomy","last_post_at":"2026-11-22T10:00:00","posts_30d":5}
	]}}}`)
	got, err := autopilotTelegramIndexRankedCandidates(data, "astronomy", time.Date(2026, 11, 24, 0, 0, 0, 0, time.UTC))
	if err != nil || len(got) != 3 || got[0].ID != "active_channel" || got[1].ID != "unknown_channel" || got[2].ID != "stale_channel" {
		t.Fatalf("unexpected ranking: %+v %v", got, err)
	}
}

func TestTelegramIndexCacheKeyNormalizesOnlySameIntent(t *testing.T) {
	key := telegramIndexCacheKey("  SMM   cases ")
	if key != telegramIndexCacheKey("smm cases") || key == telegramIndexCacheKey("smm tutorials") || key == telegramIndexCacheKey("cases smm") {
		t.Fatal("incorrect directory search identity")
	}
}

func TestTelegramPublisherSearchPrefersTopicOverActivity(t *testing.T) {
	data := []byte(`{"jsonrpc":"2.0","result":{"structuredContent":{"results":[
		{"type":"channel","username":"daily_news","telegram_url":"https://t.me/daily_news","title":"Daily News","last_post_at":"2026-11-30T12:00:00Z","posts_30d":100},
		{"type":"channel","username":"makeup_lessons","telegram_url":"https://t.me/makeup_lessons","title":"Макияж"}
	]}}}`)
	got, err := autopilotTelegramIndexRankedCandidates(data, "макияж", time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))
	if err != nil || len(got) != 2 || got[0].ID != "makeup_lessons" {
		t.Fatalf("activity displaced subject: %+v %v", got, err)
	}
}

func TestTelegramDirectoryWindowPreservesUnseenRankedChannels(t *testing.T) {
	type row struct {
		Type     string `json:"type"`
		Username string `json:"username"`
		URL      string `json:"telegram_url"`
	}
	var rows []row
	for i := 0; i < 30; i++ {
		name := fmt.Sprintf("directory_channel_%02d", i)
		rows = append(rows, row{"channel", name, "https://t.me/" + name})
	}
	data, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "result": map[string]any{"structuredContent": map[string]any{"results": rows}}})
	if err != nil {
		t.Fatal(err)
	}
	ranked, err := autopilotTelegramIndexRankedCandidates(data, "", time.Now())
	if err != nil || len(ranked) != 30 {
		t.Fatalf("bounded cache lost candidates: %d %v", len(ranked), err)
	}
	known := map[string]bool{}
	for pass := 0; pass < 4; pass++ {
		got := autopilotDirectoryWindow(ranked, known)
		if len(got) != 8 {
			t.Fatalf("pass %d: %d", pass, len(got))
		}
		for i, c := range got {
			id, ok := autopilotCandidateID(c)
			if !ok {
				t.Fatal("invalid cached identity")
			}
			if pass*8+i < 30 && known[id] {
				t.Fatalf("known source displaced novel source at pass %d index %d", pass, i)
			}
			known[id] = true
		}
	}
	if len(known) != 30 {
		t.Fatalf("only %d of 30 directory publishers explored", len(known))
	}
}

func TestPreparedTelegramSearchPreservesEveryPublicationIntent(t *testing.T) {
	for _, topic := range preparedTopics {
		for _, query := range topic.Queries {
			args := preparedTelegramBrowse(topic.Title, query, 1)
			if jx.Str(args, "query") != query || jx.Str(args, "topic") != "" || jx.Str(args, "niche") != "" || jx.Str(args, "language") != "ru" {
				t.Fatalf("catalog category replaced publication intent %q: %v", query, args)
			}
		}
	}
	recipes := preparedTelegramBrowse("Еда и кулинария", "быстрые рецепты", 1)
	street := preparedTelegramBrowse("Еда и кулинария", "уличная еда", 1)
	if telegramIndexCacheKey(string(jx.Marshal(recipes))) == telegramIndexCacheKey(string(jx.Marshal(street))) {
		t.Fatal("distinct publication searches share a category cache")
	}
	if preparedTelegramBrowse("произвольная тема", "мемы", 1) != nil {
		t.Fatal("free query restricted to prepared collections")
	}
	if jx.Int(preparedTelegramBrowse("Юмор и развлечения", "мемы", 5), "page") != 1 {
		t.Fatal("same page repeated")
	}
}
