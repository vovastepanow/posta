package posta

import (
	"context"
	"os"
	"path/filepath"
	"time"

	"posta/internal/config"
	"posta/internal/db"
	"testing"

	"posta/internal/jx"
)

// Живая проверка: настоящие запросы к площадкам. Включается POSTA_LIVE_SEARCH=1, в обычном прогоне пропускается.
func TestSearchLiveBackends(t *testing.T) {
	if os.Getenv("POSTA_LIVE_SEARCH") != "1" {
		t.Skip("живой поиск выключен: POSTA_LIVE_SEARCH=1")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	u := (&App{}).User(ctx, "", nil)
	for name, f := range map[string]func(string, int) ([]jx.M, bool, error){
		"Rutube":     func(q string, p int) ([]jx.M, bool, error) { return u.SearchRutube(q, p) },
		"9GAG":       func(q string, p int) ([]jx.M, bool, error) { return u.SearchNineGAG(q, p) },
		"Lemmy":      func(q string, p int) ([]jx.M, bool, error) { return u.SearchLemmy(q, p) },
		"Mastodon":   func(q string, p int) ([]jx.M, bool, error) { return u.SearchMastodon(q, p) },
		"Joyreactor": func(q string, p int) ([]jx.M, bool, error) { return u.SearchJoyreactor(q, p) },
	} {
		posts, _, err := f("кот", 1)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		t.Logf("%s: %d постов", name, len(posts))
	}
}

// Exercise the exact local admin probe, not just isolated parsers. The
// workflow supplies a disposable database and no paid AI credentials.
// Live outages remain visible and are not converted into successful tests.
func TestAutopilotLiveSearchDiagnostic(t *testing.T) {
	dsn := os.Getenv("POSTA_AUTOPILOT_TEST_DSN")
	if dsn == "" || os.Getenv("POSTA_AUTOPILOT_LIVE") != "1" {
		t.Skip("requires isolated PostgreSQL and POSTA_AUTOPILOT_LIVE=1")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 160*time.Second)
	defer cancel()
	d, err := db.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	_, err = d.Migrate(ctx)
	d.Close()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	a, err := New(ctx, config.Server{PostgresDSN: dsn, DataDir: dir, MediaDir: filepath.Join(dir, "media"), SecretKeyFile: filepath.Join(dir, "key"), ProxyDirect: true, Dev: true})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	snapshot := a.DiagnosticSnapshot(ctx)
	if !jx.Bool(snapshot, "direct_network") || jx.Str(jx.Map(snapshot, "database"), "status") != "ok" {
		t.Fatal("local network or database diagnostic failed")
	}
	var postsTotal, sourcesTotal int64
	for _, query := range []string{"SMM и блогинг", "photography"} {
		t.Run(query, func(t *testing.T) {
			report := a.RunPublicSearchDiagnostic(ctx, query)
			if jx.Str(report, "status") != "observed" || jx.Int(report, "model_calls") != 0 {
				t.Fatalf("diagnostic failed: status=%q", jx.Str(report, "status"))
			}
			var sources, rawPosts, ranked int64
			for _, row := range jx.List(report, "source_routes") {
				n := jx.Int(row, "unique_sources")
				sources += n
				t.Logf("SOURCE PROBE: query=%q backend=%s status=%s unique=%d", query, jx.Str(row, "backend"), jx.Str(row, "status"), n)
			}
			for _, row := range jx.List(report, "content_routes") {
				n := jx.Int(row, "raw_posts")
				rawPosts += n
				t.Logf("CONTENT PROBE: query=%q backend=%s status=%s raw=%d", query, jx.Str(row, "backend"), jx.Str(row, "status"), n)
			}
			for _, row := range jx.List(report, "content_candidates") {
				ranked += jx.Int(row, "ranked_candidates")
			}
			t.Logf("SEARCH DIAGNOSTIC TOTAL: query=%q sources=%d raw_posts=%d ranked=%d index_status=%s", query, sources, rawPosts, ranked, jx.Str(jx.Map(report, "index"), "status"))
			if sources == 0 || rawPosts == 0 || ranked == 0 {
				t.Error("live search did not return both publishers and rankable posts")
			}
			sourcesTotal += sources
			postsTotal += ranked
		})
	}
	if sourcesTotal == 0 || postsTotal == 0 {
		t.Fatal("no end-to-end search evidence")
	}
}
