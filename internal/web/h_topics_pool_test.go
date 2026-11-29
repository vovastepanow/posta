package web

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"posta/internal/config"
	"posta/internal/db"
	"posta/internal/jx"
	"posta/internal/posta"
)

func TestQuerySwitchKeepsPoolPostgres(t *testing.T) {
	dsn := os.Getenv("POSTA_TEST_PG")
	if dsn == "" {
		t.Skip("POSTA_TEST_PG not set")
	}
	ctx := context.Background()
	d, err := db.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = d.Migrate(ctx); err != nil {
		d.Close()
		t.Fatal(err)
	}
	d.Close()
	dir := t.TempDir()
	a, err := posta.New(ctx, config.Server{PostgresDSN: dsn, DataDir: dir, MediaDir: filepath.Join(dir, "media"), SecretKeyFile: filepath.Join(dir, "secret.key"), Dev: true})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	const uid = "f2222222222222222222222222222222"
	defer a.DB.Pool.Exec(ctx, "DELETE FROM users WHERE id=$1", uid)
	u := a.User(ctx, uid, nil)
	const first, second = "Fixture C++", "Fixture C#"
	if err := u.SaveSettings(jx.M{"topic": first, "topic2": "", "query": "", "video_only": false, "fresh_only": false, "media_only": false, "media_no_text": false, "active_sources_only": false}); err != nil {
		t.Fatal(err)
	}
	now := time.Now().Unix()
	post := func(key, topic string) jx.M {
		return jx.M{"image": "https://example.org/" + key + ".jpg", "topic": topic, "posted_at": now, "pooled_at": now}
	}
	combined := first + " + " + second
	const query = "обучение начинающих"
	refined := first + " ? " + query
	records := []jx.M{post("first", first), post("second", second), post("combined", combined), post("refined", refined)}
	if _, err := u.PoolUpdate(func([]jx.M) []jx.M { return records }); err != nil {
		t.Fatal(err)
	}
	if _, err := u.HistoryUpdate(func(h posta.History) posta.History {
		for _, topic := range []string{first, second, combined, refined} {
			h["liked"] = append(h["liked"], jx.M{"topic": topic, "text": "Saved " + topic, "text_post": true, "timestamp": now})
		}
		return h
	}); err != nil {
		t.Fatal(err)
	}
	save := func(action string, input jx.M, want string) {
		t.Helper()
		_, err := routes[action].fn(&Ctx{A: a, U: u, R: httptest.NewRequest("POST", "/", nil), In: input})
		if err != nil {
			t.Fatal(err)
		}
		if len(u.Pool()) != len(records) {
			t.Fatalf("%s discarded other query supply: %v", action, u.Pool())
		}
		items := u.PoolForCurrentTopic()
		if len(items) != 1 || jx.Str(items[0], "topic") != want {
			t.Fatalf("%s mixed query results: %v, want %q", action, items, want)
		}
		liked := u.ProposalItems(u.History())
		if len(liked) != 1 || jx.Str(liked[0], "topic") != want {
			t.Fatalf("%s mixed liked posts: %v, want %q", action, liked, want)
		}
		live, err := studioLive(&Ctx{A: a, U: u, R: httptest.NewRequest("GET", "/", nil)})
		if err != nil {
			t.Fatal(err)
		}
		snapshot := live.(jx.M)
		recent := jx.Maps(snapshot, "items")
		if jx.Int(snapshot, "pool") != 1 || jx.Str(snapshot, "topic") != want || len(recent) != 1 ||
			jx.Str(recent[0], "item_key") != posta.ContentItemKey(items[0]) || jx.Has(snapshot, "journal") || jx.Has(snapshot, "activity") {
			t.Fatalf("%s inconsistent compact live feed: %v", action, snapshot)
		}
	}
	save("save_topic", jx.M{"topic": second}, second)
	save("save_topic", jx.M{"topic": first}, first)
	save("save_second_topic", jx.M{"topic2": second}, combined)
	save("save_second_topic", jx.M{"topic2": ""}, first)
	save("save_query", jx.M{"query": query}, refined)
	save("save_query", jx.M{"query": ""}, first)
}
