package posta

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"posta/internal/jx"
)

func TestTelegramPostSearchValidatesProvenanceAndRanksPublishers(t *testing.T) {
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	row := func(id int, name, about string) jx.M {
		return jx.M{"id": id, "date": "2026-11-30T12:00:00", "text": "Search excerpt …",
			"telegram_url": fmt.Sprintf("https://t.me/%s/%d", name, id),
			"venue":        jx.M{"type": "channel", "username": name, "title": name, "about": about}}
	}
	posts := []jx.M{
		row(1, "incidental_news", "Politics and breaking news"),
		row(2, "specialist_blog", "Social media marketing analytics and experiments"),
		row(3, "incidental_news", "Politics and breaking news"),
		row(2, "specialist_blog", "Social media marketing analytics and experiments"), // duplicated result
	}
	foreign := row(4, "bad_redirect", "Social media marketing")
	foreign["telegram_url"] = "https://t.me.evil.org/bad_redirect/4"
	wrongAuthor := row(5, "wrong_author", "Social media marketing")
	wrongAuthor["telegram_url"] = "https://t.me/specialist_blog/5"
	stale := row(6, "stale_channel", "Social media marketing")
	stale["date"] = "2025-11-30T12:00:00"
	group := row(7, "group_chat", "Social media marketing")
	group["venue"].(jx.M)["type"] = "group"
	posts = append(posts, foreign, wrongAuthor, stale, group)
	encode := func(query string, rows []jx.M) []byte {
		return jx.Marshal(jx.M{"jsonrpc": "2.0", "result": jx.M{"structuredContent": jx.M{"query": query, "posts": rows}}})
	}
	query := "social media marketing -hiring"
	got, err := autopilotTelegramPostCandidates(encode(query, posts), query, at)
	if err != nil || len(got) != 2 || got[0].ID != "incidental_news" || got[1].ID != "specialist_blog" {
		t.Fatalf("channel profile outranked repeated post hits or invalid provenance: %+v %v", got, err)
	}
	if jx.Int(got[1].Info, "search_matching_posts") != 1 || jx.Str(got[0].Info, "text") != "" {
		t.Fatal("duplicate result counted or truncated snippet exposed as full post")
	}
	if _, err := autopilotTelegramPostCandidates(encode("other query", posts), query, at); err == nil {
		t.Fatal("query mismatch accepted")
	}
	if got, err := autopilotTelegramPostCandidates(encode(query, []jx.M{}), query, at); err != nil || len(got) != 0 {
		t.Fatalf("valid empty result: %+v %v", got, err)
	}
	for _, bad := range []string{`{}`, `{"jsonrpc":"2.0","error":{"code":429}}`, `{"jsonrpc":"2.0","result":{"isError":true}}`} {
		if _, err := autopilotTelegramPostCandidates([]byte(bad), query, at); err == nil {
			t.Fatalf("accepted %s", bad)
		}
	}
}

func TestAutopilotRetrievalOperatorsRespectIntent(t *testing.T) {
	query := autopilotRetrievalQuery("контент стратегия соцсетей", "SMM и блогинг")
	if !strings.HasPrefix(query, "контент стратегия соцсетей ") || !strings.Contains(query, "-вакансия") {
		t.Fatalf("unconstrained SMM retrieval: %q", query)
	}
	for _, topic := range []string{"Вакансии SMM", "Работа маркетолога", "Кошки", "C++"} {
		if got := autopilotRetrievalQuery(topic, topic); got != topic {
			t.Fatalf("changed explicit subject: %q", got)
		}
	}
	if telegramPostSearchCacheKey("  SOCIAL media ") != telegramPostSearchCacheKey("social media") ||
		telegramPostSearchCacheKey(query) == telegramPostSearchCacheKey("контент стратегия соцсетей") {
		t.Fatal("cache conflated distinct retrieval intents")
	}
}

func TestAutopilotQueryPlanUpgradePreservesCheckpoint(t *testing.T) {
	a := taxonomyTestUser().App
	a.LLM = nil
	job := &autopilotJob{Topic: "C++", Checkpoint: jx.Marshal(jx.M{
		"generated_queries": []string{"software"}, "query_generated_at": time.Now().Unix(),
		"query_turn": 9, "last_search_at": 123,
	})}
	query, err := a.autopilotChooseQuery(context.Background(), job)
	checkpoint := jx.Unmarshal(job.Checkpoint)
	if err != nil || query != "c++" || len(jx.Strs(checkpoint, "generated_queries")) != 0 ||
		jx.Int(checkpoint, "last_search_at") != 123 || jx.Int(checkpoint, "query_turn") != 10 {
		t.Fatalf("upgrade lost worker state or retained broad expansion: %q %+v %v", query, checkpoint, err)
	}
}

func TestAutopilotQueryExplorationAvoidsObservedNoise(t *testing.T) {
	queries := []string{"noisy", "untried", "useful"}
	scores := map[string]int64{"noisy": autopilotQueryQualityScore(1, 1, 20), "useful": autopilotQueryQualityScore(5, 2, 0)}
	if scores["noisy"] >= 0 {
		t.Fatal("observed noise was not penalized")
	}
	seen := map[string]bool{}
	for turn := int64(0); turn < 31; turn++ {
		got := autopilotSelectQuery(queries, scores, turn)
		if got == "noisy" {
			t.Fatalf("repeated known noise on turn %d", turn)
		}
		seen[got] = true
	}
	if !seen["untried"] || !seen["useful"] {
		t.Fatalf("lost exploration or useful retrieval: %v", seen)
	}
}

// Opt-in network check exercises the actual request and decoder together.
// It makes no model calls and never opens a database or delivers content.
func TestAutopilotLiveTelegramPostSearch(t *testing.T) {
	if os.Getenv("POSTA_AUTOPILOT_LIVE") != "1" {
		t.Skip("requires POSTA_AUTOPILOT_LIVE=1")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	query := autopilotRetrievalQuery("вовлеченность аудитории соцсетей", "SMM")
	got, err := (&App{}).User(ctx, "", nil).autopilotTelegramPostSearchRequest(query)
	if err != nil {
		t.Fatalf("Telegram post retrieval failed: %v", err)
	}
	t.Logf("query=%q authors=%d", query, len(got))
	for _, c := range got {
		if _, ok := autopilotCandidateID(c); !ok {
			t.Fatalf("invalid author: %+v", c)
		}
	}
}

// User-facing breadth check: keep the exact format as the retrieval subject.
// This measures public retrieval only, not editorial precision or delivery.
func TestAutopilotLiveTelegramUserTopics(t *testing.T) {
	if os.Getenv("POSTA_AUTOPILOT_LIVE") != "1" {
		t.Skip("requires POSTA_AUTOPILOT_LIVE=1")
	}
	for _, query := range []string{"смешные ситуации из жизни", "влог путешествие", "лайфхаки изучение языка", "урок макияжа", "быстрый рецепт"} {
		t.Run(query, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			got, err := (&App{}).User(ctx, "", nil).autopilotTelegramPostSearchRequest(query)
			if err != nil {
				t.Fatalf("public retrieval: %v", err)
			}
			t.Logf("query=%q authors=%d", query, len(got))
			for _, c := range autopilotDirectoryWindow(got, nil) {
				t.Logf("author=%s title=%q snippet=%q", c.ID, jx.Str(c.Info, "title"), trimRunes(jx.Str(c.Info, "search_snippet"), 220))
			}
		})
	}
}
