package posta

import (
	"context"
	"os"
	"testing"

	"posta/internal/db"
	"posta/internal/jx"
)

func TestPublicInventorySearchPostgres(t *testing.T) {
	dsn := os.Getenv("POSTA_TEST_PG")
	if dsn == "" {
		t.Skip("POSTA_TEST_PG not set")
	}
	ctx := context.Background()
	d, err := db.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if _, err := d.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	a := &App{DB: d}
	source := "integration-inventory-" + randHex(8)
	blocked := source + "-blocked"
	defer d.Pool.Exec(ctx, "DELETE FROM public_posts WHERE source_key=ANY($1::text[])", []string{source, blocked})
	matching := "https://example.com/inventory/matching"
	a.storePublicPosts(ctx, PlatformRSS, source, []jx.M{
		{"url": matching, "text": "Продвижение социальных сетей"},
		{"url": "https://example.com/inventory/english", "title": "Running campaigns"},
		{"url": "https://example.com/inventory/irrelevant", "text": "Вязание крючком"},
		{"url": "https://example.com/inventory/incomplete", "text": "Продвижение социальных сетей", "text_incomplete": true},
		{"url": "https://example.com/inventory/audio", "text": "Продвижение социальных сетей", "audios": []any{"https://example.com/episode.mp3"}},
		{"url": "https://example.com/inventory/partial-media", "text": "Продвижение социальных сетей", "attachment_inventory_incomplete": true},
		{"url": "https://example.com/inventory/sensitive", "text": "Продвижение социальных сетей", "source_sensitive": true},
		{"url": "https://example.com/inventory/legacy-safety", "text": "Продвижение социальных сетей", "tags": []string{"animals", "science", "business", "adult.erotic"}},
	})
	a.storePublicPosts(ctx, PlatformRSS, blocked, []jx.M{
		{"url": "https://example.com/inventory/blocked", "text": "Продвижение социальных сетей"},
	})
	findWith := func(sql string, args ...any) []string {
		t.Helper()
		rows, err := d.Pool.Query(ctx, sql, args...)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var urls []string
		for rows.Next() {
			var platform string
			var raw []byte
			if err := rows.Scan(&platform, &raw); err != nil {
				t.Fatal(err)
			}
			urls = append(urls, jx.Str(jx.Unmarshal(raw), "url"))
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		return urls
	}
	find := func(query string) []string {
		t.Helper()
		return findWith(publicInventorySearchSQL, query, []string{source}, 240)
	}
	// The relevant post has no topic label at all. Inflection must not hide it.
	if got := find("социальные сети"); len(got) != 1 || got[0] != matching {
		t.Fatalf("unexpected Russian candidates: %v", got)
	}
	if got := find("run campaign"); len(got) != 1 || got[0] != "https://example.com/inventory/english" {
		t.Fatalf("unexpected English candidates: %v", got)
	}
	// A complex literal request can miss every record. Its existing
	// profile alternatives should still retrieve both languages without
	// weakening the source or incomplete-content filters.
	query := "Практические кейсы продвижения без рекламных предложений"
	if got := find(query); len(got) != 0 {
		t.Fatalf("fixture no longer demonstrates literal retrieval gap: %v", got)
	}
	if got := findWith(publicInventoryFreshLooseSearchSQL, query, []string{source}, 24, now()-86400); len(got) != 1 || got[0] != matching {
		t.Fatalf("bounded recall fallback lost subject or bypassed safety: %v", got)
	}
	if got := findWith(publicInventoryFreshLooseSearchSQL, query, []string{}, 24, now()-86400); len(got) != 0 {
		t.Fatalf("empty source allowlist widened fallback: %v", got)
	}
	profile := &TopicProfile{Queries: []string{"социальные сети", "run campaign"}}
	found := map[string]bool{}
	for _, term := range publicInventoryTerms(query, topicInventoryVariants(query, QueryPlan{}, profile)) {
		for _, raw := range find(term) {
			found[raw] = true
		}
	}
	if len(found) != 2 || !found[matching] || !found["https://example.com/inventory/english"] {
		t.Fatalf("profile fallback lost a candidate or bypassed filtering: %v", found)
	}
	// With the planner unavailable, the UI's explicit refinement must not
	// suppress all subject candidates. The original intent still remains
	// first and is used for admission; no negative phrase becomes a hint.
	refined := "социальные сети ? без рекламы"
	if got := find(refined); len(got) != 0 {
		t.Fatalf("fixture no longer demonstrates refinement retrieval gap: %v", got)
	}
	fallback := queryPlanFallbackForMode(refined, true)
	found = map[string]bool{}
	for _, term := range publicInventoryTerms(refined, topicInventoryVariants(refined, fallback, nil)) {
		for _, raw := range find(term) {
			found[raw] = true
		}
	}
	if len(found) != 1 || !found[matching] {
		t.Fatalf("no-model refinement fallback failed candidate retrieval: %v", found)
	}
	// A content refresh must update the index without an AI classification.
	a.storePublicPosts(ctx, PlatformRSS, source, []jx.M{{"url": matching, "text": "История Древнего Рима"}})
	if got := find("социальные сети"); len(got) != 0 {
		t.Fatalf("stale indexed content: %v", got)
	}
	if got := find("Древний Рим"); len(got) != 1 || got[0] != matching {
		t.Fatalf("updated post missing: %v", got)
	}

	at := now()
	cutoff := at - 86400
	fresh := jx.M{"url": "https://example.com/inventory/fresh", "text": "судостроение", "posted_at": at - 3600}
	stale := jx.M{"url": "https://example.com/inventory/stale", "text": "судостроение судостроение", "posted_at": cutoff - 1}
	undated := jx.M{"url": "https://example.com/inventory/undated", "text": "судостроение"}
	a.storePublicPosts(ctx, PlatformRSS, source, []jx.M{fresh, stale, undated})
	if got := find("судостроение"); len(got) != 3 {
		t.Fatalf("historical search lost records: %v", got)
	}
	got := findWith(publicInventoryFreshSearchSQL, "судостроение", []string{source}, 240, cutoff)
	if len(got) != 2 {
		t.Fatalf("freshness filter must retain fresh and undated records: %v", got)
	}
	for _, raw := range got {
		if raw == jx.Str(stale, "url") {
			t.Fatal("stale post consumed lexical search budget")
		}
	}

	if got := findWith(publicInventoryFreshLooseSearchSQL, "новости судостроения", []string{source}, 24, cutoff); len(got) != 2 {
		t.Fatalf("loose search lost fresh/undated posts or admitted expired ones: %v", got)
	}

	model := "inventory-window-test"
	vector := make([]float32, 512)
	vector[0] = 1
	for _, p := range []jx.M{fresh, stale} {
		tag, err := d.Pool.Exec(ctx, publicEmbeddingSaveSQL, source, CandidatePostKey(p), jx.Marshal(p), model, vector, at)
		if err != nil || tag.RowsAffected() != 1 {
			t.Fatalf("save fixture vector: %v", err)
		}
	}
	got = findWith(publicEmbeddingFreshExactSQL, model, []string{source}, vector, 1, cutoff)
	if len(got) != 1 || got[0] != jx.Str(fresh, "url") {
		t.Fatalf("stale vector consumed search budget: %v", got)
	}
	for _, tc := range []struct {
		model   string
		allowed []string
		cutoff  int64
		want    bool
	}{
		{model, []string{source}, cutoff, true},
		{model, []string{blocked}, cutoff, false},
		{model, nil, cutoff, false},
		{model, []string{source}, at, false},
		{model + "-other", []string{source}, cutoff, false},
	} {
		var available bool
		err := d.Pool.QueryRow(ctx, publicEmbeddingAvailableSQL, tc.model, TopicProfileVersion, cutoff, tc.cutoff, []string{}, tc.allowed).Scan(&available)
		if err != nil || available != tc.want {
			t.Fatalf("embedding availability=%v want=%v: %v", available, tc.want, err)
		}
	}
	var indexed bool
	if err := d.Pool.QueryRow(ctx, "SELECT to_regclass('public_post_embeddings_hnsw') IS NOT NULL").Scan(&indexed); err != nil {
		t.Fatal(err)
	}
	if indexed {
		// An approximate index can return fewer than LIMIT after filtering,
		// but must never return the expired record. Exact fallback above
		// supplies the eligible result when the graph misses it.
		got = findWith(publicEmbeddingFreshVectorSQL, model, []string{source}, vector, 120, cutoff)
		for _, raw := range got {
			if raw != jx.Str(fresh, "url") {
				t.Fatalf("expired approximate result: %v", got)
			}
		}
	}
}
