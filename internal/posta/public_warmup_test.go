package posta

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"posta/internal/db"
	"posta/internal/jx"
	"posta/internal/llm"
)

func TestPublicWarmupPolicy(t *testing.T) {
	seen := map[string]bool{}
	for _, q := range publicWarmSeedQueries {
		k := autopilotTopicKey(q)
		if k == "" || seen[k] {
			t.Fatalf("duplicate starter query: %s", q)
		}
		seen[k] = true
	}
	if len(seen) != len(preparedTopics) {
		t.Fatalf("starter query count: %d", len(seen))
	}
	for _, tc := range []struct {
		s    publicWarmSupply
		want string
	}{
		{publicWarmSupply{Target: 100, Ready: 100}, "ready"},
		{publicWarmSupply{Target: 100, Ready: 80, Duplicates: 20}, "duplicates"},
		{publicWarmSupply{Target: 100, Ready: 80, MissingMedia: 20}, "missing_media"},
		{publicWarmSupply{Target: 100, PendingSources: 4}, "needs_review"},
		{publicWarmSupply{Target: 100}, "no_sources"},
		{publicWarmSupply{Target: 100, ActiveSources: 4}, "needs_content"},
	} {
		if got := tc.s.diagnosis(); got != tc.want {
			t.Fatalf("diagnosis %s want %s", got, tc.want)
		}
	}
	sm, tm, sf, tf := publicWarmBudget(5000, 2000, 10000, 3000, 1000)
	if sm != 500 || tm != 100 || sf != 5000 || tf != 1000 {
		t.Fatalf("warmup caps: %d %d %d %d", sm, tm, sf, tf)
	}
	sm, _, _, _ = publicWarmBudget(5000, 2000, 10000, 3000, 7)
	if sm != 3 {
		t.Fatalf("small provider quota not protected: %d", sm)
	}
}

func TestPublicWarmupDemandPostgres(t *testing.T) {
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
	a := &App{DB: d}
	suffix := randHex(6)
	warmTopic, ownerTopic := "Warmup test "+suffix, "Owner test "+suffix
	warmKey, ownerKey := autopilotTopicKey(warmTopic), autopilotTopicKey(ownerTopic)
	owner := "warm-test-" + suffix
	defer d.Pool.Exec(ctx, `DELETE FROM users WHERE id=$1`, owner)
	defer d.Pool.Exec(ctx, `DELETE FROM public_warm_profiles WHERE topic_key=$1`, warmKey)
	defer d.Pool.Exec(ctx, `DELETE FROM source_autopilot_jobs WHERE scope='public' AND topic_key=ANY($1::text[])`, []string{warmKey, ownerKey})
	if _, err = d.Pool.Exec(ctx, `INSERT INTO public_warm_profiles(topic_key,query) VALUES($1,$2)`, warmKey, warmTopic); err != nil {
		t.Fatal(err)
	}
	if _, err = d.Pool.Exec(ctx, `INSERT INTO users(id,created_at) VALUES($1,0)`, owner); err != nil {
		t.Fatal(err)
	}
	if err = saveAutopilotDemand(ctx, d.Pool, owner, autopilotDemandSettings{Topic: ownerTopic, Mode: "auto", PostsPerDay: 2, HorizonDays: 3}, now()); err != nil {
		t.Fatal(err)
	}
	if err = a.reconcileAutopilotMode(ctx, true, "auto", autopilotAutoScope, autopilotAutoKind); err != nil {
		t.Fatal(err)
	}
	at := time.Now()
	if _, err = d.Pool.Exec(ctx, `UPDATE source_autopilot_jobs SET next_run_at=CASE WHEN topic_key=$1 THEN $3::bigint ELSE $4::bigint END
		WHERE scope='public' AND topic_key=ANY($2::text[])`, warmKey, []string{warmKey, ownerKey}, at.Add(-1000*time.Hour).Unix(), at.Add(-900*time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}
	job, err := claimAutopilotJobKind(ctx, d.Pool, at, time.Minute, autopilotAutoKind)
	if err != nil || job == nil || job.TopicKey != ownerKey {
		t.Fatalf("warmup starved user: %+v %v", job, err)
	}
	if err = finishAutopilotJob(ctx, d, job, at.Add(time.Hour), job.Checkpoint, ""); err != nil {
		t.Fatal(err)
	}
	job, err = claimAutopilotJobKind(ctx, d.Pool, at, time.Minute, autopilotAutoKind)
	if err != nil || job == nil || job.TopicKey != warmKey {
		t.Fatalf("ownerless warmup job missing: %+v %v", job, err)
	}
	if err = withAutopilotLease(ctx, d, job, func(tx pgx.Tx) error { return ensureAutopilotShadowDemand(ctx, tx, job) }); err != nil {
		t.Fatalf("warmup demand rejected: %v", err)
	}
	// An owner subscribing to an already running warmup can claim it
	// immediately after that job finishes, without waiting for midnight.
	job.WarmOnly = true
	if err = saveAutopilotDemand(ctx, d.Pool, owner, autopilotDemandSettings{Topic: warmTopic, Mode: "auto", PostsPerDay: 2, HorizonDays: 3}, now()); err != nil {
		t.Fatal(err)
	}
	if err = finishAutopilotJob(ctx, d, job, at.Add(24*time.Hour), job.Checkpoint, "warmup_budget_exhausted"); err != nil {
		t.Fatal(err)
	}
	job, err = claimAutopilotJobKind(ctx, d.Pool, time.Now().Add(time.Second), time.Minute, autopilotAutoKind)
	if err != nil || job == nil || job.TopicKey != warmKey {
		t.Fatalf("subscriber waited for warmup quota reset: %+v %v", job, err)
	}
	if _, err = d.Pool.Exec(ctx, `DELETE FROM source_autopilot_demands WHERE user_id=$1 AND topic_key=$2`, owner, warmKey); err != nil {
		t.Fatal(err)
	}
	if _, err = d.Pool.Exec(ctx, `UPDATE public_warm_profiles SET enabled=false WHERE topic_key=$1`, warmKey); err != nil {
		t.Fatal(err)
	}
	if err = a.reconcileAutopilotMode(ctx, true, "auto", autopilotAutoScope, autopilotAutoKind); err != nil {
		t.Fatal(err)
	}
	if err = withAutopilotLease(ctx, d, job, func(tx pgx.Tx) error { return ensureAutopilotShadowDemand(ctx, tx, job) }); !errors.Is(err, errAutopilotLeaseLost) {
		t.Fatalf("disabled warmup retains lease: %v", err)
	}
}

func TestPublicWarmupFairSharePostgres(t *testing.T) {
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
	a := &App{DB: d}
	suffix := randHex(6)
	first, second := "Warm first "+suffix, "Warm second "+suffix
	firstKey, secondKey := autopilotTopicKey(first), autopilotTopicKey(second)
	keys := []string{firstKey, secondKey}
	defer d.Pool.Exec(ctx, `DELETE FROM source_autopilot_jobs WHERE scope='public' AND topic_key=ANY($1::text[])`, keys)
	defer d.Pool.Exec(ctx, `DELETE FROM public_warm_profiles WHERE topic_key=ANY($1::text[])`, keys)
	defer d.Pool.Exec(ctx, `DELETE FROM source_autopilot_budget WHERE scope=$1 OR scope=$2`, "warm:public:"+firstKey, "warm:public:"+secondKey)
	if _, err = d.Pool.Exec(ctx, `INSERT INTO public_warm_profiles(topic_key,query) VALUES($1,$2),($3,$4)`, firstKey, first, secondKey, second); err != nil {
		t.Fatal(err)
	}
	if err = a.reconcileAutopilotMode(ctx, true, "auto", autopilotAutoScope, autopilotAutoKind); err != nil {
		t.Fatal(err)
	}
	at := time.Now()
	if _, err = d.Pool.Exec(ctx, `UPDATE source_autopilot_jobs SET next_run_at=CASE WHEN topic_key=$1 THEN $3::bigint ELSE $4::bigint END
  WHERE scope='public' AND topic_key=ANY($2::text[])`, firstKey, keys, at.Add(-1000*time.Hour).Unix(), at.Add(-900*time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}
	// The first profile used a large share yesterday; its earlier due time
	// must not allow it to take the first share at every midnight reset.
	if _, err = d.Pool.Exec(ctx, `INSERT INTO source_autopilot_budget(scope,resource,day,used) VALUES($1,'llm_attempt',$2::date,20)`, "warm:public:"+firstKey, at.UTC().AddDate(0, 0, -1).Format("2006-01-02")); err != nil {
		t.Fatal(err)
	}
	job, err := claimAutopilotJobKind(ctx, d.Pool, at, time.Minute, autopilotAutoKind)
	if err != nil || job == nil || job.TopicKey != secondKey {
		t.Fatalf("under-served profile not selected: %+v %v", job, err)
	}
	if err = finishAutopilotJob(ctx, d, job, at.Add(time.Hour), job.Checkpoint, ""); err != nil {
		t.Fatal(err)
	}
	job, err = claimAutopilotJobKind(ctx, d.Pool, at, time.Minute, autopilotAutoKind)
	if err != nil || job == nil || job.TopicKey != firstKey {
		t.Fatalf("older profile starved: %+v %v", job, err)
	}
}

func TestPublicWarmBudgetSnapshotRespectsSharedLedger(t *testing.T) {
	at := time.Date(2026, 11, 29, 22, 0, 0, 0, time.UTC)
	got := publicWarmBudgetSnapshot(10, 100, 2, 60, 3, 500, at)
	if jx.Int(got, "model_remaining") != 3 || jx.Int(got, "fetch_remaining") != 40 ||
		jx.Int(got, "model_used") != 2 || jx.Int(got, "resets_at") != at.Add(2*time.Hour).Unix() {
		t.Fatalf("incorrect warm allowance: %v", got)
	}
	got = publicWarmBudgetSnapshot(10, 100, 20, 200, 300, 300, at)
	if jx.Int(got, "model_remaining") != 0 || jx.Int(got, "fetch_remaining") != 0 {
		t.Fatalf("overdrawn warm budget: %v", got)
	}
}

func TestWarmBudgetRecoveryChecksEveryLedgerPostgres(t *testing.T) {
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
	tx, err := d.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	a := &App{DB: d, LLM: llm.NewRouter(llm.NewOllama("http://127.0.0.1:1"), llm.NewOpenRouter("", "", "", ""))}
	key := autopilotTopicKey("budget recovery " + randHex(6))
	if _, err = tx.Exec(ctx, `INSERT INTO public_warm_profiles(topic_key,query) VALUES($1,'recovery');`, key); err != nil {
		t.Fatal(err)
	}
	if _, err = tx.Exec(ctx, `INSERT INTO source_autopilot_jobs(scope,topic_key,kind,topic,reason,next_run_at,requested_at,last_error) VALUES('public',$1,'auto_discovery','recovery','public_warmup',$2,0,'warmup_budget_exhausted')`, key, now()+86400); err != nil {
		t.Fatal(err)
	}
	sm, tm, sf, tf := a.TInt("autopilot_model_server_daily"), a.TInt("autopilot_model_topic_daily"), a.TInt("autopilot_fetch_server_daily"), a.TInt("autopilot_fetch_topic_daily")
	wm, wt, wf, wft := publicWarmBudget(sm, tm, sf, tf, a.LLM.Settings().FreeDailyLimit)
	caps := []struct {
		scope, resource string
		cap             int
	}{{"server", "llm_attempt", sm}, {"public:" + key, "llm_attempt", tm}, {"server", "public_fetch", sf}, {"public:" + key, "public_fetch", tf}, {"warm:server", "llm_attempt", wm}, {"warm:public:" + key, "llm_attempt", wt}, {"warm:server", "public_fetch", wf}, {"warm:public:" + key, "public_fetch", wft}}
	for _, cap := range caps {
		if _, err = tx.Exec(ctx, `INSERT INTO source_autopilot_budget(scope,resource,day,used) VALUES($1,$2,(now() AT TIME ZONE 'UTC')::date,0) ON CONFLICT(scope,resource,day) DO UPDATE SET used=0`, cap.scope, cap.resource); err != nil {
			t.Fatal(err)
		}
	}
	for _, cap := range caps {
		if _, err = tx.Exec(ctx, `UPDATE source_autopilot_budget SET used=$3 WHERE scope=$1 AND resource=$2 AND day=(now() AT TIME ZONE 'UTC')::date`, cap.scope, cap.resource, cap.cap); err != nil {
			t.Fatal(err)
		}
		if err = a.resumePublicWarmBudget(ctx, tx, "public", "auto_discovery"); err != nil {
			t.Fatal(err)
		}
		var reason string
		if err = tx.QueryRow(ctx, `SELECT last_error FROM source_autopilot_jobs WHERE scope='public' AND topic_key=$1`, key).Scan(&reason); err != nil {
			t.Fatal(err)
		}
		if reason != "warmup_budget_exhausted" {
			t.Fatalf("ignored exhausted %s %s", cap.scope, cap.resource)
		}
		if _, err = tx.Exec(ctx, `UPDATE source_autopilot_budget SET used=0 WHERE scope=$1 AND resource=$2 AND day=(now() AT TIME ZONE 'UTC')::date`, cap.scope, cap.resource); err != nil {
			t.Fatal(err)
		}
	}
	if err = a.resumePublicWarmBudget(ctx, tx, "public", "auto_discovery"); err != nil {
		t.Fatal(err)
	}
	var reason string
	var next int64
	if err = tx.QueryRow(ctx, `SELECT last_error,next_run_at FROM source_autopilot_jobs WHERE scope='public' AND topic_key=$1`, key).Scan(&reason, &next); err != nil {
		t.Fatal(err)
	}
	if reason != "" || next > now()+30 {
		t.Fatalf("capacity did not resume warmup: %s %d", reason, next)
	}
}
