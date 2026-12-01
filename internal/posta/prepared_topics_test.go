package posta

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"posta/internal/config"
	"posta/internal/db"
	"posta/internal/jx"
	"posta/internal/llm"
)

func TestPreparedReadinessRequiresFiftyCheckedPosts(t *testing.T) {
	ready := jx.M{"enabled": true, "checked_at": now(), "ready_count": 50}
	if !preparedCollectionReady(ready, true) {
		t.Fatal("50 checked posts not ready")
	}
	for _, patch := range []jx.M{{"ready_count": 49}, {"stale": true}, {"enabled": false}, {"checked_at": 0}} {
		if preparedCollectionReady(jx.Merge(ready, patch), true) {
			t.Fatalf("false readiness: %v", patch)
		}
	}
	if preparedCollectionReady(ready, false) || IsPreparedTopic("рецепты без сахара") {
		t.Fatal("free search advertised as prepared")
	}
	partial := jx.Merge(ready, jx.M{"ready_count": 1})
	if !preparedCollectionSelectable(partial, true) || !preparedCollectionSelectable(jx.Merge(partial, jx.M{"stale": true}), true) {
		t.Fatal("checked partial stock must be selectable for recipient revalidation")
	}
	for _, patch := range []jx.M{{"ready_count": 0}, {"checked_at": 0}, {"enabled": false}} {
		if preparedCollectionSelectable(jx.Merge(partial, patch), true) {
			t.Fatalf("unavailable stock selectable: %v", patch)
		}
	}
	if preparedCollectionSelectable(partial, false) {
		t.Fatal("disabled warmup selectable")
	}
	for _, topic := range preparedTopics {
		if topic.Description == "" || len(topic.Queries) == 0 || !IsPreparedTopic(topic.Title) {
			t.Fatalf("incomplete collection: %v", topic)
		}
	}
}

func TestPreparedEntryDoesNotSearchDefaultTopic(t *testing.T) {
	for _, raw := range []jx.M{nil, {}, DefaultSettings(), {"topic": "мемы", "content_choice_made": false}} {
		if contentTopicChosen(raw) {
			t.Fatalf("implicit default started search: %v", raw)
		}
	}
	if !contentTopicChosen(jx.M{"topic": "старый выбранный запрос"}) ||
		!contentTopicChosen(jx.M{"topic": "Еда и кулинария", "content_choice_made": true}) {
		t.Fatal("explicit or legacy selection was lost")
	}
}

func TestPreparedSearchUsesPublishedFacetsWithoutPlanningModel(t *testing.T) {
	u := taxonomyTestUser()
	u.LLM = llm.NewRouter(llm.NewOllama("http://127.0.0.1:1"), llm.NewOpenRouter("http://127.0.0.1:1", "test", "", ""))
	for _, topic := range preparedTopics {
		job := &autopilotJob{Topic: topic.Title, Checkpoint: jx.Marshal(jx.M{"generated_queries": []string{"unrelated stale expansion"}})}
		query, err := u.App.autopilotChooseQuery(context.Background(), job)
		if err != nil || query != autopilotCleanQuery(topic.Queries[0]) {
			t.Fatalf("fixed facet planning: %q %v", query, err)
		}
		if jx.Int(jx.Unmarshal(job.Checkpoint), "query_attempted_at") != 0 {
			t.Fatal("spent planning budget on published collection")
		}
		if p := u.TopicProfileEnsure(topic.Title); p == nil || p.Criteria == "" || len(p.Queries) == 0 {
			t.Fatal("collection profile requires generation")
		}
	}
}

func TestPreparedImmediateDeliveryFiftyPostsPostgres(t *testing.T) {
	dsn := os.Getenv("POSTA_AUTOPILOT_TEST_DSN")
	if dsn == "" {
		t.Skip("requires isolated PostgreSQL")
	}
	ctx := context.Background()
	d, err := db.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if _, err = d.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	topic := "Еда и кулинария"
	key := autopilotTopicKey(topic)
	suffix := randHex(6)
	owner, other := "prepared-"+suffix, "prepared-other-"+suffix
	a := &App{DB: d, LLM: llm.NewRouter(llm.NewOllama("http://127.0.0.1:1"), llm.NewOpenRouter("", "", "", "")), Cfg: config.Server{MediaDir: t.TempDir(), MediaURL: "/media"}}
	if err = a.LoadCatalog(ctx); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{owner, other} {
		if _, err = d.Pool.Exec(ctx, `INSERT INTO users(id,created_at) VALUES($1,0)`, id); err != nil {
			t.Fatal(err)
		}
		defer d.Pool.Exec(ctx, `DELETE FROM users WHERE id=$1`, id)
		if err = a.User(ctx, id, nil).SaveSettings(jx.M{"topic": topic, "active_sources_only": false, "topic_formats": jx.M{TopicNorm(topic): jx.M{"media": "optional"}}}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = d.Pool.Exec(ctx, `INSERT INTO public_warm_profiles(topic_key,query) VALUES($1,$2) ON CONFLICT(topic_key) DO UPDATE SET enabled=true`, key, topic); err != nil {
		t.Fatal(err)
	}
	defer d.Pool.Exec(ctx, `DELETE FROM public_warm_profiles WHERE topic_key=$1`, key)
	if err = saveAutopilotDemand(ctx, d.Pool, other, autopilotDemandSettings{Topic: topic, Mode: "auto", PostsPerDay: 5, HorizonDays: 20}, now()); err != nil {
		t.Fatal(err)
	}
	a.Mem = NewMemCache(1000)
	verified := map[string]preparedFormatDecision{}
	var entries []jx.M
	for n := 0; n < 50; n++ {
		feed := fmt.Sprintf("https://example.org/prepared-%s/%d/feed", suffix, n/5)
		source := "rss:" + feed
		state := "active"
		if n/5%2 == 0 {
			state = "probation"
		}
		entries = append(entries, jx.M{"id": feed, "autopilot_managed": true, "autopilot_profiles": jx.M{key: jx.M{"topic": topic, "state": state}}})
		post := jx.M{"url": fmt.Sprintf("https://example.org/prepared-%s/%d/post", suffix, n), "text": fmt.Sprintf("Проверенный рецепт %d, ингредиенты и подробное приготовление: %s", n, randHex(100)), "posted_at": now(), "text_post": true}
		reason := ""
		if n < 5 {
			id := "recipe" + suffix
			source = "telegram:" + id
			post["url"] = fmt.Sprintf("https://t.me/%s/%d", id, n+1)
			post["source_url"] = "https://t.me/" + id
			post["source_key"] = source
			state, reason = "candidate", "publisher_plan_rebuild"
			if _, err = d.Pool.Exec(ctx, `INSERT INTO public_posts(source_key,post_key,platform,data,first_seen,last_seen)
				VALUES($1,$2,$3,$4,$5,$5)`, source, CandidatePostKey(post), PlatformTelegram, jx.Marshal(post), now()); err != nil {
				t.Fatal(err)
			}
			defer d.Pool.Exec(ctx, "DELETE FROM public_posts WHERE source_key=$1", source)
		}
		analysis := jx.M{"advertising": false, "topic_match": true, "relevance": 95, "model": "test", "prepared_format": "рецепт или способ приготовления", "evidence": "recipe", "description": "Рецепт", "why_relevant": "Еда", "tags": []any{}}
		verified[preparedFormatKey(post, analysis)] = preparedFormatDecision{"рецепт или способ приготовления", now()}
		if _, err = d.Pool.Exec(ctx, `INSERT INTO source_autopilot_sources(scope,topic_key,source_id,state,reason,policy_version,first_seen_at) VALUES('public',$1,$2,$5,$6,$3,$4) ON CONFLICT DO NOTHING`, key, source, TopicProfileVersion, now(), state, reason); err != nil {
			t.Fatal(err)
		}
		defer d.Pool.Exec(ctx, `DELETE FROM source_autopilot_sources WHERE scope='public' AND topic_key=$1 AND source_id=$2`, key, source)
		if _, err = d.Pool.Exec(ctx, `INSERT INTO source_autopilot_content_results(scope,topic_key,source_id,post_hash,post,analysis,published_at,assessed_at,policy_version,input_revision)
			VALUES('public',$1,$2,$3,$4,$5,$6,$6,$7,posta_autopilot_input_revision($4::jsonb))`, key, source, repeatDigest(CandidatePostKey(post)), jx.Marshal(post), jx.Marshal(analysis), now(), TopicProfileVersion); err != nil {
			t.Fatal(err)
		}
		defer d.Pool.Exec(ctx, `DELETE FROM source_autopilot_content_results WHERE scope='public' AND topic_key=$1 AND source_id=$2`, key, source)
	}
	if _, err = a.UpdateCatalog(ctx, func(c *SourceDB) bool { c.RSS = append(c.RSS, entries...); return true }); err != nil {
		t.Fatal(err)
	}
	defer a.UpdateCatalog(ctx, func(c *SourceDB) bool {
		var keep []jx.M
		for _, e := range c.RSS {
			if !strings.Contains(jx.Str(e, "id"), "prepared-"+suffix) {
				keep = append(keep, e)
			}
		}
		c.RSS = keep
		return true
	})
	a.Mem.Set(shelfReviewCacheKey, verified, time.Hour)
	u := a.User(ctx, owner, nil)
	start := time.Now()
	count, err := u.HydratePreparedTopic(topic)
	if err != nil || count != 50 {
		t.Fatalf("immediate stock: count=%d err=%v pool=%d", count, err, len(u.Pool()))
	}
	t.Logf("delivered 50 cached posts in %s without a search lease", time.Since(start))
	if len(a.User(ctx, other, nil).Pool()) != 0 {
		t.Fatal("interactive delivery filled another subscriber")
	}
	if count, err = u.HydratePreparedTopic(topic); err != nil || count != 50 || len(u.Pool()) != 50 {
		t.Fatalf("repeat import duplicated stock: %d %v", count, err)
	}
	if err = u.SourceAutopilotPause(topic, true); err != nil {
		t.Fatal(err)
	}
	if _, err = u.HydratePreparedTopic(topic); err != nil {
		t.Fatal(err)
	}
	if len(u.Pool()) != 50 {
		t.Fatal("paused selection changed existing stock")
	}
}

func TestPreparedStockRespectsAuthorsAndDuplicates(t *testing.T) {
	var posts []jx.M
	for n := 0; n < 60; n++ {
		posts = append(posts, jx.M{"url": fmt.Sprintf("https://example.org/post/%d", n), "source_key": "rss:https://example.org/feed"})
	}
	if n := preparedStockCount(posts, 100); n != 10 {
		t.Fatalf("one publisher advertised %d posts", n)
	}
	for n := 0; n < 10; n++ {
		p := jx.Copy(posts[n])
		p["source_key"] = "rss:https://other.example/feed"
		posts = append(posts, p)
	}
	if n := preparedStockCount(posts, 100); n != 10 {
		t.Fatalf("reposts inflated stock: %d", n)
	}
	if topicSourcePoolLimit("free query", 1, 100, 100) != 1 || topicSourcePoolLimit("Еда и кулинария", 1, 100, 100) != 10 {
		t.Fatal("prepared and free quotas mixed")
	}
}

func TestPreparedSupplyFirstHasBoundedExploration(t *testing.T) {
	at := int64(100000)
	if !autopilotPreparedSupplyFirst("Лайфстайл", 1, at-3600, at) {
		t.Fatal("repeated discovery instead of replenishment")
	}
	if autopilotPreparedSupplyFirst("free query", 1, at-3600, at) || autopilotPreparedSupplyFirst("Лайфстайл", 0, at-3600, at) || autopilotPreparedSupplyFirst("Лайфстайл", 1, at-21600, at) {
		t.Fatal("exploration suppressed")
	}
}

func TestReviewBatchContinuationNeedsActualProgress(t *testing.T) {
	for _, tc := range []struct {
		outcome string
		want    bool
	}{{"verdict_completed", true}, {"already_assessed", false}, {"video_attempted", false}, {"video_unavailable_or_deferred", false}} {
		trace := &autopilotPostAudit{entries: []jx.M{{"outcome": tc.outcome, "eligible": true}, {"outcome": "review_batch_deferred"}}}
		if autopilotPostAuditBatchPending(trace) != tc.want {
			t.Fatalf("continuation for %s", tc.outcome)
		}
		trace.entries[0]["eligible"] = false
		if autopilotPostAuditBatchPending(trace) {
			t.Fatal("empty yield received fast continuation")
		}
		trace.entries[0]["eligible"] = true
		trace.entries[1]["outcome"] = "text_deferred_batch_limit"
		if autopilotPostAuditBatchPending(trace) != tc.want {
			t.Fatalf("text continuation for %s", tc.outcome)
		}
	}
}

func TestReplannedPublisherReturnsOnlyCurrentPublicPostForNewAssessment(t *testing.T) {
	dsn := os.Getenv("POSTA_AUTOPILOT_TEST_DSN")
	if dsn == "" {
		t.Skip("requires isolated PostgreSQL")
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
	key, source := randHex(6), "telegram:recipe"+randHex(5)
	job := &autopilotJob{TopicKey: key}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := d.Pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO source_autopilot_sources(scope,topic_key,source_id,state,reason,policy_version,first_seen_at) VALUES('public',$1,$2,'candidate','publisher_plan_rebuild',$3,$4)", key, source, TopicProfileVersion, now())
	defer d.Pool.Exec(ctx, "DELETE FROM source_autopilot_sources WHERE topic_key=$1", key)
	post := jx.M{"source_key": source, "url": "https://t.me/" + strings.TrimPrefix(source, "telegram:") + "/1", "text": "Описание блюда и способ приготовления", "posted_at": now()}
	exec("INSERT INTO public_posts(source_key,post_key,platform,data,first_seen,last_seen) VALUES($1,$2,$3,$4,$5,$5)", source, CandidatePostKey(post), PlatformTelegram, jx.Marshal(post), now())
	defer d.Pool.Exec(ctx, "DELETE FROM public_posts WHERE source_key=$1", source)
	exec(`INSERT INTO source_autopilot_content_results(scope,topic_key,source_id,post_hash,post,analysis,published_at,assessed_at,policy_version,input_revision)
 VALUES('public',$1,$2,posta_public_post_hash($3),$4,'{"topic_match":true}',$5,$5,$6,posta_autopilot_input_revision($4::jsonb))`, key, source, CandidatePostKey(post), jx.Marshal(post), now(), TopicProfileVersion)
	defer d.Pool.Exec(ctx, "DELETE FROM source_autopilot_content_results WHERE topic_key=$1", key)
	got, err := a.postsFromReplannedPublishers(ctx, job)
	if err != nil || len(got[PlatformTelegram]) != 1 || jx.Has(got[PlatformTelegram][0], "topic_match") {
		t.Fatalf("expected raw publication, err=%v rows=%v", err, got)
	}
	exec(`UPDATE public_posts SET data=jsonb_set(data,'{text}','"Изменённый пост"') WHERE source_key=$1`, source)
	got, err = a.postsFromReplannedPublishers(ctx, job)
	if err != nil || len(got) != 0 {
		t.Fatalf("superseded post returned: %v %v", got, err)
	}
}
