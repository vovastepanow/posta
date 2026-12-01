package posta

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"posta/internal/config"
	"posta/internal/db"
	"posta/internal/jx"
	"posta/internal/llm"
)

func catalogTestDB(t *testing.T) *db.DB {
	t.Helper()
	dsn := os.Getenv("POSTA_AUTOPILOT_TEST_DSN")
	if dsn == "" {
		t.Skip("requires isolated PostgreSQL")
	}
	d, err := db.Open(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	if _, err = d.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	return d
}

func TestPublicCatalogCapacityPostgres(t *testing.T) {
	d := catalogTestDB(t)
	ctx := context.Background()
	tx, err := d.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	var before, bytes int64
	if err = tx.QueryRow(ctx, `SELECT posts,data_bytes FROM public_catalog_capacity WHERE singleton FOR UPDATE`).Scan(&before, &bytes); err != nil {
		t.Fatal(err)
	}
	if _, err = tx.Exec(ctx, `UPDATE public_catalog_capacity SET max_posts=$1,max_data_bytes=$2`, before+1, bytes+10000); err != nil {
		t.Fatal(err)
	}
	source := "capacity-" + randHex(6)
	put := func(key, text string) int64 {
		t.Helper()
		tag, err := tx.Exec(ctx, `INSERT INTO public_posts(source_key,post_key,platform,data,first_seen,last_seen)
 VALUES($1,$2,'rss',jsonb_build_object('text',$3::text),1,1) ON CONFLICT(source_key,post_key) DO UPDATE SET data=EXCLUDED.data`, source, key, text)
		if err != nil {
			t.Fatal(err)
		}
		return tag.RowsAffected()
	}
	if put("a", "Original breakfast recipe") != 1 || put("b", "Too many posts") != 0 {
		t.Fatal("post admission ceiling ignored")
	}
	if put("a", "Updated breakfast recipe") != 1 {
		t.Fatal("full catalog blocked existing post update")
	}
	var count int64
	if err = tx.QueryRow(ctx, `SELECT posts FROM public_catalog_capacity`).Scan(&count); err != nil || count != before+1 {
		t.Fatalf("upsert double-counted: %d %v", count, err)
	}
	if _, err = tx.Exec(ctx, `UPDATE public_catalog_capacity SET max_data_bytes=data_bytes`); err != nil {
		t.Fatal(err)
	}
	if put("a", strings.Repeat("growth", 100)) != 1 {
		t.Fatal("full catalog did not invalidate edited post")
	}
	var incomplete bool
	if err = tx.QueryRow(ctx, `SELECT data @> '{"text_incomplete":true}' FROM public_posts WHERE source_key=$1 AND post_key='a'`, source).Scan(&incomplete); err != nil || !incomplete {
		t.Fatal("stale content remained searchable after failed replacement", err)
	}
	if _, err = tx.Exec(ctx, `DELETE FROM public_posts WHERE source_key=$1`, source); err != nil {
		t.Fatal(err)
	}
	var remainingBytes int64
	if err = tx.QueryRow(ctx, `SELECT posts,data_bytes FROM public_catalog_capacity`).Scan(&count, &remainingBytes); err != nil || count != before || remainingBytes != bytes {
		t.Fatalf("capacity not released: %d/%d %d/%d %v", count, before, remainingBytes, bytes, err)
	}
}

func TestPublicFacetsCrossQueryAndRevisionPostgres(t *testing.T) {
	d := catalogTestDB(t)
	ctx := context.Background()
	a := &App{DB: d}
	source := "rss:https://example.org/facets/" + randHex(6)
	defer d.Pool.Exec(ctx, `DELETE FROM public_posts WHERE source_key=$1`, source)
	post := jx.M{"url": "https://example.org/breakfast/" + randHex(6), "text": "Веганский завтрак без духовки. Банан и овсяные хлопья.", "posted_at": now()}
	a.storePublicPosts(ctx, PlatformRSS, source, []jx.M{post})
	key := CandidatePostKey(post)
	facets := validatedPublicFacets(jx.Str(post, "text"), []jx.M{
		{"kind": "subject", "label": "завтрак", "evidence": "Веганский завтрак"},
		{"kind": "constraint", "label": "без духовки", "evidence": "без духовки"},
		{"kind": "ingredient", "label": "банан", "evidence": "Банан"},
		{"kind": "constraint", "label": "без сахара", "evidence": "не существующая цитата"},
	})
	if len(facets) != 3 {
		t.Fatalf("unsupported facet retained: %v", facets)
	}
	save := func(raw jx.M, revision int64) int64 {
		t.Helper()
		tag, err := d.Pool.Exec(ctx, publicFacetSaveSQL, source, key, jx.Marshal(raw), jx.Marshal(facets), now(), "test", revision)
		if err != nil {
			t.Fatal(err)
		}
		return tag.RowsAffected()
	}
	if save(post, 0) != 1 {
		t.Fatal("facet save failed")
	}
	sibling := jx.Merge(post, jx.M{"url": "https://example.org/unreviewed-sibling/" + randHex(6)})
	a.storePublicPosts(ctx, PlatformRSS, source, []jx.M{sibling})
	// The old topic proof need not exist any more. Only this described
	// publication is discoverable; its unreviewed sibling is not imported.
	rows, err := d.Pool.Query(ctx, publicDirectInventorySearchSQL, "банан", TopicProfileVersion, now()-86400, 10, []string{source}, now()-86400)
	if err != nil {
		t.Fatal(err)
	}
	var urls []string
	for rows.Next() {
		var sourceID, platform string
		var raw []byte
		if err = rows.Scan(&sourceID, &platform, &raw); err != nil {
			t.Fatal(err)
		}
		urls = append(urls, jx.Str(jx.Unmarshal(raw), "url"))
	}
	err = rows.Err()
	rows.Close()
	if err != nil || len(urls) != 1 || urls[0] != jx.Str(post, "url") {
		t.Fatalf("exact-post discovery widened to author: %v %v", urls, err)
	}
	for _, query := range []string{"завтрак", "банан", "без духовки"} {
		rows, err := d.Pool.Query(ctx, publicFacetSearchBaseSQL, query, []string{source}, 10, now()-86400)
		if err != nil {
			t.Fatal(err)
		}
		count := 0
		for rows.Next() {
			count++
		}
		err = rows.Err()
		rows.Close()
		if err != nil || count != 1 {
			t.Fatalf("cross-query retrieval %q: %d %v", query, count, err)
		}
	}
	changed := jx.Merge(post, jx.M{"text": "Ремонт автомобильных дисков"})
	a.storePublicPosts(ctx, PlatformRSS, source, []jx.M{changed})
	if save(post, 0) != 0 {
		t.Fatal("stale facet result applied after content edit")
	}
	var count int
	if err := d.Pool.QueryRow(ctx, `SELECT count(*) FROM public_post_facets WHERE source_key=$1`, source).Scan(&count); err != nil || count != 0 {
		t.Fatal("old facets survived revision", err)
	}
	if save(changed, 0) != 1 {
		t.Fatal("new revision did not accept fresh result")
	}
	if _, err := d.Pool.Exec(ctx, `UPDATE public_posts SET media_observation_revision=1 WHERE source_key=$1`, source); err != nil {
		t.Fatal(err)
	}
	if save(changed, 0) != 0 {
		t.Fatal("stale media observation applied")
	}
}

func TestColdMediaEvictionPinsPersonalDataPostgres(t *testing.T) {
	d := catalogTestDB(t)
	ctx := context.Background()
	a := &App{DB: d, Cfg: config.Server{MediaDir: t.TempDir(), MediaURL: "/media", MediaMaxBytes: 250, DiskReserveBytes: 1}}
	owner := "media-pin-" + randHex(6)
	source := "rss:https://example.org/media-pin/" + randHex(6)
	if _, err := d.Pool.Exec(ctx, `INSERT INTO users(id,created_at) VALUES($1,0)`, owner); err != nil {
		t.Fatal(err)
	}
	defer d.Pool.Exec(ctx, `DELETE FROM users WHERE id=$1`, owner)
	defer d.Pool.Exec(ctx, `DELETE FROM public_posts WHERE source_key=$1`, source)
	locals := []string{}
	for i := 0; i < 4; i++ {
		local, err := a.MediaWrite(MediaCacheName(randHex(6), "jpg"), make([]byte, 60))
		if err != nil {
			t.Fatal(err)
		}
		locals = append(locals, local)
		old := time.Now().Add(-48 * time.Hour)
		if err = os.Chtimes(a.MediaPath(local), old, old); err != nil {
			t.Fatal(err)
		}
		a.storePublicPosts(ctx, PlatformRSS, source, []jx.M{{"url": "https://example.org/" + randHex(6), "text": "Public cached publication", "image_local": local}})
	}
	if _, err := d.Pool.Exec(ctx, `INSERT INTO pool_items(user_id,position,image_key,data) VALUES($1,0,'pool',jsonb_build_object('image_local',$2::text))`, owner, locals[0]); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Pool.Exec(ctx, `INSERT INTO history_items(user_id,collection,position,image_key,data) VALUES($1,'liked',0,'history',jsonb_build_object('image_local',$2::text))`, owner, locals[1]); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Pool.Exec(ctx, `INSERT INTO outbox(id,user_id,publish_at,status,data) VALUES($1,$2,0,'queued',jsonb_build_object('image_local',$3::text))`, randHex(12), owner, locals[2]); err != nil {
		t.Fatal(err)
	}
	a.trimPublicMedia(ctx)
	for i, local := range locals {
		exists := fileExists(a.MediaPath(local))
		if exists != (i < 3) {
			t.Fatalf("file %d exists=%v", i, exists)
		}
	}
	var count int
	if err := d.Pool.QueryRow(ctx, `SELECT count(*) FROM public_posts WHERE source_key=$1`, source).Scan(&count); err != nil || count != 4 {
		t.Fatal("media eviction deleted searchable catalog", err)
	}
}

func TestSavedFreeQueryImmediateDeliveryPostgres(t *testing.T) {
	d := catalogTestDB(t)
	ctx := context.Background()
	a := &App{DB: d, LLM: llm.NewRouter(llm.NewOllama("http://127.0.0.1:1"), llm.NewOpenRouter("", "", "", ""))}
	if err := a.LoadCatalog(ctx); err != nil {
		t.Fatal(err)
	}
	owner := "saved-query-" + randHex(6)
	topic := "Рецепты завтрака с бананом " + randHex(6)
	key := autopilotTopicKey(topic)
	feed := "https://example.org/saved-query/" + randHex(6)
	source := "rss:" + feed
	if _, err := d.Pool.Exec(ctx, `INSERT INTO users(id,created_at) VALUES($1,0)`, owner); err != nil {
		t.Fatal(err)
	}
	defer d.Pool.Exec(ctx, `DELETE FROM users WHERE id=$1`, owner)
	defer d.Pool.Exec(ctx, `DELETE FROM source_autopilot_sources WHERE scope='public' AND topic_key=$1`, key)
	defer d.Pool.Exec(ctx, `DELETE FROM source_autopilot_content_results WHERE scope='public' AND topic_key=$1`, key)
	defer d.Pool.Exec(ctx, `DELETE FROM public_posts WHERE source_key=$1`, source)
	u := a.User(ctx, owner, nil)
	if err := u.SaveSettings(jx.M{"topic": topic, "active_sources_only": false, "topic_formats": jx.M{TopicNorm(topic): jx.M{"media": "optional"}}}); err != nil {
		t.Fatal(err)
	}
	post := jx.M{"url": "https://example.org/recipe/" + randHex(6), "text": "Проверенный рецепт завтрака: банан, овсянка, подробное приготовление.", "posted_at": now(), "text_post": true}
	analysis := jx.M{"advertising": false, "topic_match": true, "relevance": 95, "model": "test", "evidence": "банан", "description": "Рецепт завтрака", "why_relevant": "Завтрак с бананом", "tags": []any{}}
	if _, err := d.Pool.Exec(ctx, `INSERT INTO source_autopilot_sources(scope,topic_key,source_id,state,policy_version,first_seen_at) VALUES('public',$1,$2,'active',$3,$4)`, key, source, TopicProfileVersion, now()); err != nil {
		t.Fatal(err)
	}
	if _, err := a.UpdateCatalog(ctx, func(c *SourceDB) bool {
		c.RSS = append(c.RSS, jx.M{"id": feed, "autopilot_managed": true, "autopilot_profiles": jx.M{key: jx.M{"topic": topic, "state": "active"}}})
		return true
	}); err != nil {
		t.Fatal(err)
	}
	defer a.UpdateCatalog(ctx, func(c *SourceDB) bool {
		var keep []jx.M
		for _, e := range c.RSS {
			if jx.Str(e, "id") != feed {
				keep = append(keep, e)
			}
		}
		c.RSS = keep
		return true
	})
	if _, err := d.Pool.Exec(ctx, `INSERT INTO source_autopilot_content_results(scope,topic_key,source_id,post_hash,post,analysis,published_at,assessed_at,policy_version)
 VALUES('public',$1,$2,$3,$4,$5,$6,$6,$7)`, key, source, repeatDigest(CandidatePostKey(post)), jx.Marshal(post), jx.Marshal(analysis), now(), TopicProfileVersion); err != nil {
		t.Fatal(err)
	}
	if count, err := u.HydrateSavedTopic(topic); err != nil || count != 1 {
		t.Fatalf("free query saved supply: %d %v pool=%d", count, err, len(u.Pool()))
	}
	if count, err := u.HydrateSavedTopic(topic); err != nil || count != 1 || len(u.Pool()) != 1 {
		t.Fatal("duplicate immediate import", count, err)
	}
	if err := u.SourceAutopilotPause(topic, true); err != nil {
		t.Fatal(err)
	}
	if _, err := u.HydrateSavedTopic(topic); err != nil {
		t.Fatal(err)
	}
	var paused bool
	if err := d.Pool.QueryRow(ctx, `SELECT paused FROM source_autopilot_demands WHERE user_id=$1 AND topic_key=$2`, owner, key).Scan(&paused); err != nil || !paused {
		t.Fatal("hydration overrode pause", err)
	}
}

func TestPopularWarmProfilesFollowDemandPostgres(t *testing.T) {
	d := catalogTestDB(t)
	ctx := context.Background()
	a := &App{DB: d}
	if err := a.LoadCatalog(ctx); err != nil {
		t.Fatal(err)
	}
	topic := "Завтрак без духовки " + randHex(6)
	single := topic + " редкий"
	key := autopilotTopicKey(topic)
	defer d.Pool.Exec(ctx, `DELETE FROM public_warm_profiles WHERE topic_key=ANY($1::text[])`, []string{key, autopilotTopicKey(single)})
	ids := []string{"catalog-a-" + randHex(6), "catalog-b-" + randHex(6)}
	for _, id := range ids {
		if _, err := d.Pool.Exec(ctx, `INSERT INTO users(id,created_at) VALUES($1,0)`, id); err != nil {
			t.Fatal(err)
		}
		defer d.Pool.Exec(ctx, `DELETE FROM users WHERE id=$1`, id)
		if err := saveAutopilotDemand(ctx, d.Pool, id, autopilotDemandSettings{Topic: topic, Mode: "auto", PostsPerDay: 5, HorizonDays: 20}, now()); err != nil {
			t.Fatal(err)
		}
	}
	if err := saveAutopilotDemand(ctx, d.Pool, ids[0], autopilotDemandSettings{Topic: single, Mode: "auto", PostsPerDay: 5, HorizonDays: 20}, now()); err != nil {
		t.Fatal(err)
	}
	if err := a.refreshPopularWarmProfiles(ctx); err != nil {
		t.Fatal(err)
	}
	var enabled bool
	var users int
	if err := d.Pool.QueryRow(ctx, `SELECT enabled,demand_users FROM public_warm_profiles WHERE topic_key=$1`, key).Scan(&enabled, &users); err != nil || !enabled || users != 2 {
		t.Fatalf("popular query not prepared: %v %d %v", enabled, users, err)
	}
	var count int
	if err := d.Pool.QueryRow(ctx, `SELECT count(*) FROM public_warm_profiles WHERE topic_key=$1`, autopilotTopicKey(single)).Scan(&count); err != nil || count != 0 {
		t.Fatal("one-off search prewarmed", err)
	}
	for _, row := range a.User(ctx, ids[0], nil).publicWarmStatus() {
		if jx.Str(row, "query") == topic {
			t.Fatal("private demand exposed in public starter list")
		}
	}
	if _, err := d.Pool.Exec(ctx, `UPDATE source_autopilot_demands SET paused=true WHERE user_id=$1`, ids[1]); err != nil {
		t.Fatal(err)
	}
	if err := a.refreshPopularWarmProfiles(ctx); err != nil {
		t.Fatal(err)
	}
	if err := d.Pool.QueryRow(ctx, `SELECT enabled FROM public_warm_profiles WHERE topic_key=$1`, key).Scan(&enabled); err != nil || enabled {
		t.Fatal("stale demand kept running", err)
	}
}
