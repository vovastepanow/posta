package posta

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"posta/internal/jx"
	"posta/internal/llm"
	"sync/atomic"
	"testing"
)

func TestPublisherCorpusPreservesPostsAndRevisionsPostgres(t *testing.T) {
	d := catalogTestDB(t)
	ctx := context.Background()
	a := &App{DB: d}
	id := "publisher_test_" + randHex(6)
	source := "telegram:" + id
	defer d.Pool.Exec(ctx, `DELETE FROM publisher_retrieval_sources WHERE source_key=$1`, source)
	defer d.Pool.Exec(ctx, `DELETE FROM public_posts WHERE source_key=$1`, source)
	item := publisherCorpusItem{Candidate: DiscoveryCandidate{Platform: PlatformTelegram, ID: id, Info: jx.M{"title": "Corpus test"}}, Posts: []jx.M{{"url": "https://t.me/" + id + "/1", "text": "Рецепт домашнего супа с овощами", "image": "https://example.org/soup.jpg", "posted_at": now()}}}
	if err := a.storePublisherObservation(ctx, item, 200); err != nil {
		t.Fatal(err)
	}
	load := func() jx.M {
		t.Helper()
		items, err := a.loadPublisherCorpus(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, i := range items {
			s, _ := autopilotCandidateID(i.Candidate)
			if s == source && len(i.Posts) == 1 {
				return i.Posts[0]
			}
		}
		t.Fatal("observed public source not reusable")
		return nil
	}
	if p := load(); jx.Str(p, "image") == "" || jx.Str(p, "source_key") != source {
		t.Fatalf("lost native media/identity: %#v", p)
	}
	item.Posts[0]["text"] = "Теперь публикация посвящена ремонту автомобиля"
	if err := a.storePublisherObservation(ctx, item, 200); err != nil {
		t.Fatal(err)
	}
	if jx.Str(load(), "text") != jx.Str(item.Posts[0], "text") {
		t.Fatal("old content survived edit")
	}
	var sources int
	if err := d.Pool.QueryRow(ctx, `SELECT count(*) FROM source_autopilot_sources WHERE source_id=$1`, source).Scan(&sources); err != nil || sources != 0 {
		t.Fatal("observation admitted publisher", err)
	}
}

func TestPublisherIntentResumesPartialBatchPostgres(t *testing.T) {
	d := catalogTestDB(t)
	ctx := context.Background()
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		count := 6
		if n == 2 {
			count = 0
		}
		if n >= 3 {
			count = 1
		}
		var rows []jx.M
		for i := 0; i < count; i++ {
			rows = append(rows, jx.M{"id": i, "matching_posts": []int{0}, "direct_evidence": []jx.M{{"post": 0, "quote": "различный текст"}}, "uncertain": false})
		}
		message := string(jx.Marshal(jx.M{"sources": rows}))
		w.Header().Set("Content-Type", "application/json")
		w.Write(jx.Marshal(jx.M{"choices": []jx.M{{"message": jx.M{"content": message}}}}))
	}))
	defer server.Close()
	a := &App{DB: d, LLM: llm.NewRouter(llm.NewOllama(""), llm.NewOpenRouter(server.URL, "test", "", ""))}
	a.LLM.LoadSettings = func() llm.Settings {
		s := llm.Preset("free")
		s.Roles[llm.RoleSmart] = llm.RoleConfig{Primary: llm.Target{Provider: "openrouter", Model: "judge:free"}, Fallback: llm.Off}
		return s
	}
	topic := "тема " + randHex(6)
	var items []publisherCorpusItem
	for i := 0; i < 7; i++ {
		url := fmt.Sprintf("https://t.me/one_feed/%d", i+1)
		items = append(items, publisherCorpusItem{Documents: []string{fmt.Sprint("различный текст ", i)}, URLs: []string{url}, Posts: []jx.M{{"url": url}}, Candidate: DiscoveryCandidate{Platform: PlatformTelegram, ID: "one_feed"}})
	}
	first, err := a.rerankPublisherCorpus(ctx, topic, topic, items)
	if err == nil || len(first) != 6 || calls.Load() != 2 {
		t.Fatalf("lost verified batch: results=%d calls=%d err=%v", len(first), calls.Load(), err)
	}
	items[0], items[6] = items[6], items[0]
	second, err := a.rerankPublisherCorpus(ctx, topic, topic, items)
	if err != nil || len(second) != 7 || calls.Load() != 3 {
		t.Fatalf("retry failed: results=%d calls=%d err=%v", len(second), calls.Load(), err)
	}
	selection := publisherSearchSelection(second, nil)
	if len(selection.Sources) != 0 || len(selection.Posts[PlatformTelegram]) != 7 {
		t.Fatal(selection)
	}
	items[0].Documents = []string{"отредактированный пост"}
	if _, err = a.rerankPublisherCorpus(ctx, topic, topic, items); err != nil || calls.Load() != 4 {
		t.Fatalf("edited post reused stale verdict: %v", err)
	}
}
