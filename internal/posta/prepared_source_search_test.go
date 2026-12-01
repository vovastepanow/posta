package posta

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"posta/internal/db"
	"posta/internal/jx"
)

func TestPreparedPublisherRoutesSearchPublishersAcrossCorpora(t *testing.T) {
	enabled := []string{"Telegram", "YouTube", "Rutube", "ВКонтакте", "Новости RSS", "Bluesky", "Mastodon", "Хабр", "Lemmy"}
	seen := map[string]bool{}
	for turn := int64(1); turn <= 6; turn++ {
		order := preparedPublisherBackendOrder("Красота, мода и здоровье", "домашняя тренировка", enabled, turn)
		if len(order) < 2 || order[0] != "YouTube" {
			t.Fatalf("workout creators lost first route: %v", order)
		}
		seen[order[1]] = true
		if order[1] == "Telegram" {
			t.Fatal("directory displaced a working workout-video corpus")
		}

		for _, name := range order {
			if name == "Новости RSS" || name == "Bluesky" || name == "Mastodon" {
				t.Fatalf("unrelated or live-audited noisy corpus used: %v", order)
			}
		}
	}
	if fallback := preparedPublisherBackendOrder("Красота, мода и здоровье", "домашняя тренировка", []string{"Telegram"}, 1); len(fallback) != 1 || fallback[0] != "Telegram" {
		t.Fatal("explicit platform configuration lost its fallback")
	}
	if !seen["Rutube"] || !seen["ВКонтакте"] {
		t.Fatalf("publisher corpus starved: %v", seen)
	}
	if preparedPublisherBackendOrder("arbitrary query", "workout", enabled, 1) != nil {
		t.Fatal("free search restricted to prepared routes")
	}
	if got := preparedPublisherQuery("Красота, мода и здоровье", "домашняя тренировка", "YouTube"); got != "тренировка дома" {
		t.Fatal(got)
	}
	if got := preparedPublisherQuery("arbitrary query", "домашняя тренировка", "YouTube"); got != "домашняя тренировка" {
		t.Fatal("rewrote arbitrary intent")
	}
}

func TestPreparedPublisherCannotBeInferredFromAnIncidentalPost(t *testing.T) {
	a := &App{}
	job := &autopilotJob{Scope: autopilotAutoScope, Kind: autopilotAutoKind, Topic: "Юмор и развлечения", TopicKey: autopilotTopicKey("Юмор и развлечения")}
	// These paths return before any DB access. Science may supply one funny
	// post, but must not be recruited wholesale into the humor publisher list.
	for _, run := range []func() error{
		func() error { return a.autopilotConsumeCitations(context.Background(), job) },
		func() error { return a.autopilotConsumeSourceHints(context.Background(), job, 8) },
		func() error { return a.autopilotNominateIndexedSources(context.Background(), job, 8) },
		func() error { return a.autopilotAssessCachedBacklog(context.Background(), job) },
	} {
		if err := run(); err != nil {
			t.Fatal(err)
		}
	}
	sources, err := a.autopilotVerifiedDirectSources(context.Background(), job, []DiscoveryCandidate{{Platform: PlatformRSS, ID: "https://pikabu.ru/community/science"}})
	if err != nil || len(sources) != 0 {
		t.Fatalf("one post recruited whole science feed: %v %v", sources, err)
	}
}

func TestPreparedPublisherRebuildPreservesManualAndConfirmedSourcesPostgres(t *testing.T) {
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
	topic := "Юмор и развлечения"
	key := autopilotTopicKey(topic)
	suffix := randHex(6)
	a := &App{DB: d}
	if err = a.LoadCatalog(ctx); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"source_autopilot_jobs", "source_autopilot_sources", "source_autopilot_decisions", "source_autopilot_query_sources", "source_autopilot_overrides"} {
		defer d.Pool.Exec(ctx, `DELETE FROM `+table+` WHERE scope='public' AND topic_key=$1`, key)
	}
	if _, err = d.Pool.Exec(ctx, `INSERT INTO public_warm_profiles(topic_key,query) VALUES($1,$2) ON CONFLICT(topic_key) DO UPDATE SET enabled=true`, key, topic); err != nil {
		t.Fatal(err)
	}
	defer d.Pool.Exec(ctx, `DELETE FROM public_warm_profiles WHERE topic_key=$1`, key)
	job := &autopilotJob{Scope: autopilotAutoScope, Kind: autopilotAutoKind, Topic: topic, TopicKey: key, Token: suffix, Generation: 1, Checkpoint: jx.Marshal(jx.M{"last_search_at": 42})}
	if _, err = d.Pool.Exec(ctx, `INSERT INTO source_autopilot_jobs(scope,topic_key,kind,topic,reason,requested_at,next_run_at,lease_token,lease_until,generation) VALUES('public',$1,$2,$3,'test',0,0,$4,$5,1)`, key, job.Kind, topic, suffix, now()+600); err != nil {
		t.Fatal(err)
	}
	sources := map[string]string{}
	for _, tc := range []struct{ name, state, origin string }{{"incidental", "probation", "indexed_post"}, {"old-directory", "probation", "directory"}, {"confirmed", "active", "directory"}, {"pinned", "probation", "citation"}, {"manual", "probation", "directory"}, {"rejected", "rejected", "directory"}} {
		source := fmt.Sprintf("rss:https://example.org/publisher-%s/%s/feed", suffix, tc.name)
		sources[tc.name] = source
		if _, err = d.Pool.Exec(ctx, `INSERT INTO source_autopilot_sources(scope,topic_key,source_id,state,policy_version,first_seen_at,evidence) VALUES('public',$1,$2,$3,$4,$5,$6)`, key, source, tc.state, TopicProfileVersion, now(), jx.Marshal(jx.M{"discovery_origin": tc.origin, "previous_proof": "keep in decision history"})); err != nil {
			t.Fatal(err)
		}
		defer d.Pool.Exec(ctx, `DELETE FROM source_registry WHERE source_id=$1`, source)
	}
	manualID := strings.TrimPrefix(sources["manual"], "rss:")
	if _, err = a.UpdateCatalog(ctx, func(c *SourceDB) bool {
		c.RSS = append(c.RSS, jx.M{"id": manualID, "topics": []any{topic}})
		for _, name := range []string{"incidental", "old-directory"} {
			c.RSS = append(c.RSS, jx.M{"id": strings.TrimPrefix(sources[name], "rss:"), "topics": []any{topic}, "autopilot_managed": true, "autopilot_profiles": jx.M{key: jx.M{"topic": topic, "state": "probation"}}})
		}
		return true
	}); err != nil {
		t.Fatal(err)
	}
	defer a.UpdateCatalog(ctx, func(c *SourceDB) bool {
		var keep []jx.M
		for _, r := range c.RSS {
			if !strings.Contains(jx.Str(r, "id"), "publisher-"+suffix) {
				keep = append(keep, r)
			}
		}
		c.RSS = keep
		return true
	})
	if _, err = d.Pool.Exec(ctx, `INSERT INTO source_autopilot_overrides(scope,owner_id,topic_key,source_id,decision,updated_at) VALUES('public','',$1,$2,'pinned',$3)`, key, sources["pinned"], now()); err != nil {
		t.Fatal(err)
	}
	if err = a.rebuildPreparedPublisherSearch(ctx, job); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"incidental": "candidate", "old-directory": "candidate", "confirmed": "active", "pinned": "probation", "manual": "probation", "rejected": "rejected"} {
		var state string
		if err = d.Pool.QueryRow(ctx, `SELECT state FROM source_autopilot_sources WHERE scope='public' AND topic_key=$1 AND source_id=$2`, key, sources[name]).Scan(&state); err != nil || state != want {
			t.Fatalf("%s: state=%s want=%s err=%v", name, state, want, err)
		}
	}
	if err = a.autopilotQueueSourceReaudit(ctx, job); err != nil {
		t.Fatal(err)
	}
	if err = a.reconcileAutopilotProjections(ctx, job); err != nil {
		t.Fatal(err)
	}
	for _, entry := range a.Catalog().RSS {
		if (jx.Str(entry, "id") == strings.TrimPrefix(sources["incidental"], "rss:") || jx.Str(entry, "id") == strings.TrimPrefix(sources["old-directory"], "rss:")) && a.CatalogEntryMatchesTopic(entry, topic, false) {
			t.Fatal("old automatic publisher remained selected after rebuild")
		}
	}
	var parkedAt int64
	if err = d.Pool.QueryRow(ctx, `SELECT next_check_at FROM source_autopilot_sources WHERE scope='public' AND topic_key=$1 AND source_id=$2`, key, sources["incidental"]).Scan(&parkedAt); err != nil || parkedAt <= now()+86400 {
		t.Fatalf("legacy reaudit revived incidental author: %d %v", parkedAt, err)
	}
	totals, err := readAutopilotSourceTotals(ctx, d.Pool, job.Scope, key)
	if err != nil || totals.Candidates != 0 {
		t.Fatalf("old queue still advertised for review: %+v %v", totals, err)
	}
	queue, err := readAutopilotQueueSnapshot(ctx, d.Pool, job.Scope, key, time.Now())
	if err != nil || queue.Totals.Candidates != 0 {
		t.Fatalf("old queue returned through diagnostic counts: %+v %v", queue.Totals, err)
	}
	known, err := a.autopilotKnownSearchSources(ctx, job)
	if err != nil || known[sources["incidental"]] || !known[sources["pinned"]] {
		t.Fatalf("wrong rediscovery set: %v %v", known, err)
	}
	source := sources["old-directory"]
	if err = registerAutopilotCandidateWithEvidence(ctx, d, job, source, "discovered", jx.Marshal(jx.M{"discovery_origin": "indexed_post"}), time.Now()); err != nil {
		t.Fatal(err)
	}
	var reason string
	d.Pool.QueryRow(ctx, `SELECT reason FROM source_autopilot_sources WHERE scope='public' AND topic_key=$1 AND source_id=$2`, key, source).Scan(&reason)
	if reason != "publisher_plan_rebuild" {
		t.Fatal("incidental post revived publisher")
	}
	if err = registerAutopilotCandidateWithEvidence(ctx, d, job, source, "discovered", jx.Marshal(jx.M{"discovery_origin": "directory", "search_query": "мемы"}), time.Now()); err != nil {
		t.Fatal(err)
	}
	if err = a.rebuildPreparedPublisherSearch(ctx, job); err != nil {
		t.Fatal(err)
	}
	if err = d.Pool.QueryRow(ctx, `SELECT reason FROM source_autopilot_sources WHERE scope='public' AND topic_key=$1 AND source_id=$2`, key, source).Scan(&reason); err != nil || reason != "discovered" {
		t.Fatalf("publisher query did not restore normal review or rebuild repeated: %s %v", reason, err)
	}
	var previous string
	if err = d.Pool.QueryRow(ctx, `SELECT old_state FROM source_autopilot_decisions WHERE scope='public' AND topic_key=$1 AND source_id=$2 AND reason='publisher_plan_rebuild'`, key, source).Scan(&previous); err != nil || previous != "probation" {
		t.Fatalf("lost previous decision: %s %v", previous, err)
	}
	if err = setAutopilotSourceOverride(ctx, d, job.Scope, "", key, sources["incidental"], "pinned", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err = d.Pool.QueryRow(ctx, `SELECT reason,next_check_at FROM source_autopilot_sources WHERE scope='public' AND topic_key=$1 AND source_id=$2`, key, sources["incidental"]).Scan(&reason, &parkedAt); err != nil || reason != "manual_publisher_review" || parkedAt > now()+1 {
		t.Fatalf("explicit manual choice could not restore review: %s %d %v", reason, parkedAt, err)
	}

}
