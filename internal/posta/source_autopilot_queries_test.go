package posta

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"posta/internal/db"
	"posta/internal/jx"
	"posta/internal/llm"
)

func TestAutopilotGeneratesQueriesThroughModelGate(t *testing.T) {
	calls, gates := 0, 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		_ = json.NewEncoder(w).Encode(jx.M{"choices": []any{jx.M{"message": jx.M{"content": `{"queries":["новый вариант"]}`}}}})
	}))
	defer server.Close()
	a := taxonomyTestUser().App
	a.LLM = llm.NewRouter(llm.NewOllama("http://127.0.0.1:1"), llm.NewOpenRouter(server.URL, "test", "", ""))
	a.LLM.LoadSettings = func() llm.Settings {
		s := llm.Preset("free")
		s.Roles[llm.RoleSmart] = llm.RoleConfig{Primary: llm.Target{Provider: "openrouter", Model: "example:free"}}
		return s
	}
	ctx := llm.WithCallGate(context.Background(), func(context.Context, llm.Target) error { gates++; return nil })
	job := &autopilotJob{Scope: autopilotAutoScope, Kind: autopilotAutoKind, Topic: "Необычная тема", TopicKey: autopilotTopicKey("Необычная тема"), Checkpoint: []byte(`{}`)}
	if _, err := a.autopilotChooseQuery(ctx, job); err != nil {
		t.Fatal(err)
	}
	checkpoint := jx.Unmarshal(job.Checkpoint)
	if calls < 1 || gates != calls || len(jx.Strs(checkpoint, "generated_queries")) != 1 {
		t.Fatalf("calls=%d gates=%d checkpoint=%+v", calls, gates, checkpoint)
	}
}

// A transient OpenRouter failure must not mark query generation as successful
// for seven days. The following run should retry without exhausting the
// discovery worker's existing local query options.
func TestAutopilotQueryGenerationRetriesAfterProviderFailure(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":{"message":"temporarily unavailable"}}`))
			return
		}
		_ = json.NewEncoder(w).Encode(jx.M{"choices": []any{jx.M{"message": jx.M{"content": `{"queries":["новый поисковый запрос"]}`}}}})
	}))
	defer server.Close()
	a := taxonomyTestUser().App
	a.LLM = llm.NewRouter(llm.NewOllama("http://127.0.0.1:1"), llm.NewOpenRouter(server.URL, "test", "", ""))
	a.LLM.LoadSettings = func() llm.Settings {
		s := llm.Preset("free")
		s.Roles[llm.RoleSmart] = llm.RoleConfig{Primary: llm.Target{Provider: "openrouter", Model: "example:free"}, Fallback: llm.Off}
		return s
	}
	job := &autopilotJob{Scope: autopilotAutoScope, Kind: autopilotAutoKind, Topic: "Необычная тема", TopicKey: autopilotTopicKey("Необычная тема"), Checkpoint: []byte(`{}`)}
	if _, err := a.autopilotChooseQuery(context.Background(), job); err != nil {
		t.Fatal(err)
	}
	failed := jx.Unmarshal(job.Checkpoint)
	if jx.Int(failed, "query_generated_at") != 0 || jx.Int(failed, "query_attempted_at") == 0 {
		t.Fatalf("failed provider call must store retry backoff, not a successful generation: %+v", failed)
	}
	attempts := calls
	if _, err := a.autopilotChooseQuery(context.Background(), job); err != nil {
		t.Fatal(err)
	}
	if calls != attempts {
		t.Fatalf("provider retried during one-hour backoff: before=%d after=%d", attempts, calls)
	}
	failed = jx.Unmarshal(job.Checkpoint)
	failed["query_attempted_at"] = time.Now().Add(-2 * time.Hour).Unix()
	job.Checkpoint = jx.Marshal(failed)
	if _, err := a.autopilotChooseQuery(context.Background(), job); err != nil {
		t.Fatal(err)
	}
	recovered := jx.Unmarshal(job.Checkpoint)
	if calls < 2 || jx.Int(recovered, "query_generated_at") == 0 || len(jx.Strs(recovered, "generated_queries")) != 1 {
		t.Fatalf("calls=%d checkpoint=%+v", calls, recovered)
	}
}

func TestAutopilotQueryUsesObservedYieldAndExploresPostgres(t *testing.T) {
	dsn := os.Getenv("POSTA_AUTOPILOT_TEST_DSN")
	if dsn == "" {
		t.Skip("set POSTA_AUTOPILOT_TEST_DSN to an isolated database")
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
	const topic, scope = "Тематика эксперимента", "test-query-learning"
	key := autopilotTopicKey(topic)
	for _, table := range []string{"source_autopilot_query_sources", "source_autopilot_post_evidence", "source_autopilot_sources", "source_autopilot_collection_passes"} {
		if _, err = d.Pool.Exec(ctx, `DELETE FROM `+table+` WHERE scope=$1 AND topic_key=$2`, scope, key); err != nil {
			t.Fatal(err)
		}
		defer d.Pool.Exec(context.Background(), `DELETE FROM `+table+` WHERE scope=$1 AND topic_key=$2`, scope, key)
	}
	// Historical taxonomy queries must not enter the literal search plan.
	a := &App{DB: d, catalog: &Catalog{idx: buildTopicIndex([]*Topic{{ID: "test", Title: topic, Queries: []string{"старый запрос"}}})}}
	if profile := a.discoveryIntentProfile(topic); profile == nil || len(profile.Queries) != 0 {
		t.Fatalf("legacy taxonomy queries leaked into discovery: %+v", profile)
	}
	// Independent variants now come from this job's model checkpoint.
	job := &autopilotJob{Scope: scope, Topic: topic, TopicKey: key, Checkpoint: []byte(`{"query_plan_version": 2, "generated_queries":["вариант альфа","вариант бета"]}`)}
	query, err := a.autopilotChooseQuery(ctx, job)
	if err != nil || query != "вариант альфа" {
		t.Fatalf("first exploration: %q %v", query, err)
	}
	if _, err = d.Pool.Exec(ctx, `INSERT INTO source_autopilot_query_sources(scope,topic_key,query,source_id,discovered_at) VALUES($1,$2,'вариант альфа','rss:test',1)`, scope, key); err != nil {
		t.Fatal(err)
	}
	if _, err = d.Pool.Exec(ctx, `INSERT INTO source_autopilot_sources(scope,topic_key,source_id,state,policy_version,first_seen_at) VALUES($1,$2,'rss:test','active',$3,1)`, scope, key, TopicProfileVersion); err != nil {
		t.Fatal(err)
	}
	if _, err = d.Pool.Exec(ctx, `INSERT INTO source_autopilot_post_evidence(scope,topic_key,source_id,post_hash,content_hash,policy_version,published_at,observed_at,relevant,eligible,advertising) VALUES($1,$2,'rss:test','post','content',$4,$3,$3,true,true,false)`, scope, key, time.Now().Unix(), TopicProfileVersion); err != nil {
		t.Fatal(err)
	}
	observed, err := a.autopilotObservedContent(ctx, job)
	if err != nil || len(observed) != 0 {
		t.Fatalf("insufficient coverage counted: %+v %v", observed, err)
	}
	stamp := time.Now().Unix()
	if _, err = d.Pool.Exec(ctx, `INSERT INTO source_autopilot_collection_passes(scope,topic_key,source_id,slot,fetched_at,fetched_count) VALUES($1,$2,'rss:test',1,$3,1),($1,$2,'rss:test',2,$4,1)`, scope, key, stamp, stamp-86400); err != nil {
		t.Fatal(err)
	}
	observed, err = a.autopilotObservedContent(ctx, job)
	if err != nil || len(observed["rss:test"]) != 1 {
		t.Fatalf("covered yield: %+v %v", observed, err)
	}
	query, err = a.autopilotChooseQuery(ctx, job)
	if err != nil || query != "вариант альфа" {
		t.Fatalf("observed yield ignored: %q %v", query, err)
	}
	if _, err = d.Pool.Exec(ctx, `UPDATE source_autopilot_sources SET state='rejected' WHERE scope=$1 AND topic_key=$2 AND source_id='rss:test'`, scope, key); err != nil {
		t.Fatal(err)
	}
	query, err = a.autopilotChooseQuery(ctx, job)
	if err != nil || query != strings.ToLower(topic) {
		t.Fatalf("rejected source still rewarded instead of cold-start rotation: %q %v", query, err)
	}
	if _, err = d.Pool.Exec(ctx, `UPDATE source_autopilot_sources SET state='active' WHERE scope=$1 AND topic_key=$2 AND source_id='rss:test'`, scope, key); err != nil {
		t.Fatal(err)
	}
	if _, err = d.Pool.Exec(ctx, `INSERT INTO source_autopilot_post_evidence(scope,topic_key,source_id,post_hash,content_hash,policy_version,published_at,observed_at,relevant,eligible,advertising) VALUES($1,$2,'rss:clone','clone','content',$4,$3,$3,true,true,false)`, scope, key, time.Now().Unix(), TopicProfileVersion); err != nil {
		t.Fatal(err)
	}
	query, err = a.autopilotChooseQuery(ctx, job)
	if err != nil || query != "вариант альфа" {
		t.Fatalf("duplicated content rewarded as unique yield: %q %v", query, err)
	}
	// Restore a genuine positive signal before testing exploitation plus
	// exploration; cold-start rotation is tested independently above.
	if _, err = d.Pool.Exec(ctx, `DELETE FROM source_autopilot_post_evidence WHERE scope=$1 AND topic_key=$2 AND source_id='rss:clone'`, scope, key); err != nil {
		t.Fatal(err)
	}
	job.Checkpoint = []byte(`{"query_turn":4,"query_plan_version": 2, "generated_queries":["вариант альфа","вариант бета"]}`)
	query, err = a.autopilotChooseQuery(ctx, job)
	if err != nil || query != "вариант бета" {
		t.Fatalf("exploration stopped: %q %v", query, err)
	}
	job.Checkpoint = []byte(`{"query_turn":8,"query_plan_version": 2, "generated_queries":["вариант альфа","вариант бета","вариант гамма"]}`)
	query, err = a.autopilotChooseQuery(ctx, job)
	if err != nil || query != "вариант гамма" {
		t.Fatalf("generated variant ignored: %q %v", query, err)
	}
	// A legacy preliminary rejection without explicit off-topic evidence
	// is unknown, not a negative training example.
	if _, err = d.Pool.Exec(ctx, `INSERT INTO source_autopilot_sources(scope,topic_key,source_id,state,reason,policy_version,first_seen_at) VALUES($1,$2,'rss:beta','active','observed_useful',$3,1),($1,$2,'rss:negative','rejected','preliminary_topic_mismatch',$3,1)`, scope, key, TopicProfileVersion); err != nil {
		t.Fatal(err)
	}
	if _, err = d.Pool.Exec(ctx, `INSERT INTO source_autopilot_query_sources(scope,topic_key,query,source_id,discovered_at) VALUES($1,$2,'вариант бета','rss:beta',1),($1,$2,'вариант альфа','rss:negative',1)`, scope, key); err != nil {
		t.Fatal(err)
	}
	if _, err = d.Pool.Exec(ctx, `INSERT INTO source_autopilot_post_evidence(scope,topic_key,source_id,post_hash,content_hash,policy_version,published_at,observed_at,relevant,eligible,advertising) VALUES($1,$2,'rss:beta','beta-post','beta-content',$4,$3,$3,true,true,false)`, scope, key, stamp, TopicProfileVersion); err != nil {
		t.Fatal(err)
	}
	job.Checkpoint = []byte(`{"query_turn":1,"query_plan_version": 2, "generated_queries":["вариант альфа","вариант бета"]}`)
	query, err = a.autopilotChooseQuery(ctx, job)
	if err != nil || query != "вариант альфа" {
		t.Fatalf("unconfirmed negative evidence penalized query: %q %v", query, err)
	}
	if _, err = d.Pool.Exec(ctx, `UPDATE source_autopilot_sources SET evidence='{"preliminary_off_topic_confirmed":true}'::jsonb WHERE scope=$1 AND topic_key=$2 AND source_id='rss:negative'`, scope, key); err != nil {
		t.Fatal(err)
	}
	job.Checkpoint = []byte(`{"query_turn":1,"query_plan_version": 2, "generated_queries":["вариант альфа","вариант бета"]}`)
	query, err = a.autopilotChooseQuery(ctx, job)
	if err != nil || query != "вариант бета" {
		t.Fatalf("confirmed off-topic source did not penalize query: %q %v", query, err)
	}
	// A superseded positive assessment cannot reward the old query or
	// claim that the source is still capable of supplying useful posts.
	if _, err = d.Pool.Exec(ctx, `UPDATE source_autopilot_post_evidence SET policy_version=$3 WHERE scope=$1 AND topic_key=$2 AND source_id='rss:test'`, scope, key, TopicProfileVersion-1); err != nil {
		t.Fatal(err)
	}
	if _, err = d.Pool.Exec(ctx, `INSERT INTO source_autopilot_post_evidence(scope,topic_key,source_id,post_hash,content_hash,policy_version,published_at,observed_at,relevant,eligible,advertising) VALUES($1,$2,'rss:test','post','content',$4,$3,$3,false,false,false)`, scope, key, stamp, TopicProfileVersion); err != nil {
		t.Fatal(err)
	}
	observed, err = a.autopilotObservedContent(ctx, job)
	if err != nil || len(observed["rss:test"]) != 0 {
		t.Fatalf("obsolete positive verdict counted as useful: %+v %v", observed, err)
	}
	// Remove the independent rejection so the old alpha query would
	// win an otherwise tied score if the superseded post still counted.
	if _, err = d.Pool.Exec(ctx, `UPDATE source_autopilot_sources SET evidence='{}'::jsonb WHERE scope=$1 AND topic_key=$2 AND source_id='rss:negative'`, scope, key); err != nil {
		t.Fatal(err)
	}
	job.Checkpoint = []byte(`{"query_turn":1,"query_plan_version": 2, "generated_queries":["вариант альфа","вариант бета"]}`)
	query, err = a.autopilotChooseQuery(ctx, job)
	if err != nil || query != "вариант бета" {
		t.Fatalf("superseded verdict rewarded query: %q %v", query, err)
	}

	// A feed edit invalidates the same-version positive observation too.
	// Use a real indexed identity and the canonical input revision.
	input := jx.M{"url": "https://example.test/query-learning", "text": "Полный текст исходной записи", "text_post": true}
	postKey := CandidatePostKey(input)
	hash := repeatDigest(postKey)
	defer d.Pool.Exec(ctx, "DELETE FROM public_posts WHERE source_key=$1 AND post_key=$2", "rss:beta", postKey)
	if _, err := d.Pool.Exec(ctx, `UPDATE source_autopilot_post_evidence SET post_hash=$3,
		input_revision=posta_autopilot_input_revision($4::jsonb) WHERE scope=$1 AND topic_key=$2 AND source_id='rss:beta'`,
		scope, key, hash, jx.Marshal(input)); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Pool.Exec(ctx, `INSERT INTO public_posts(source_key,post_key,platform,data,first_seen,last_seen)
		VALUES('rss:beta',$1,'rss',$2,$3,$3)`, postKey, jx.Marshal(input), stamp); err != nil {
		t.Fatal(err)
	}
	job.Checkpoint = []byte(`{"query_turn":1,"query_plan_version": 2, "generated_queries":["вариант альфа","вариант бета"]}`)
	query, err = a.autopilotChooseQuery(ctx, job)
	if err != nil || query != "вариант бета" {
		t.Fatalf("current indexed positive not rewarded: %q %v", query, err)
	}
	if _, err := d.Pool.Exec(ctx, `UPDATE public_posts SET data=data||'{"text_incomplete":true}'::jsonb WHERE source_key='rss:beta' AND post_key=$1`, postKey); err != nil {
		t.Fatal(err)
	}
	job.Checkpoint = []byte(`{"query_turn":2,"query_plan_version": 2, "generated_queries":["вариант альфа","вариант бета"]}`)
	query, err = a.autopilotChooseQuery(ctx, job)
	if err != nil || query != strings.ToLower(topic) {
		t.Fatalf("superseded indexed content rewarded query: %q %v", query, err)
	}
}

func TestAutopilotQueryQualityPrefersCleanSourcesOverRawVolume(t *testing.T) {
	clean := autopilotQueryQualityScore(8, 4, 0)
	noisy := autopilotQueryQualityScore(500, 4, 100)
	if clean <= noisy {
		t.Fatalf("raw post volume outweighed source precision: clean=%d noisy=%d", clean, noisy)
	}
	if autopilotQueryQualityScore(0, 0, 0) != 0 || autopilotQueryQualityScore(0, 0, 20) >= 0 {
		t.Fatal("unknown queries must stay neutral and bad queries must have a negative score")
	}
	if autopilotQueryQualityScore(8, 4, 0) <= autopilotQueryQualityScore(8, 1, 0) {
		t.Fatal("independent useful sources must beat one prolific source")
	}
}

func TestAutopilotQueryBudgetFailurePreservesAttempt(t *testing.T) {
	a := taxonomyTestUser().App
	a.LLM = llm.NewRouter(llm.NewOllama("http://127.0.0.1:1"), llm.NewOpenRouter("http://127.0.0.1:1", "test", "", ""))
	a.LLM.LoadSettings = func() llm.Settings {
		s := llm.Preset("free")
		s.Roles[llm.RoleSmart] = llm.RoleConfig{Primary: llm.Target{Provider: "openrouter", Model: "example:free"}, Fallback: llm.Off}
		return s
	}
	ctx := withAutopilotBudgetTracker(context.Background())
	gates := 0
	ctx = llm.WithCallGate(ctx, func(ctx context.Context, _ llm.Target) error {
		gates++
		return noteAutopilotBudgetError(ctx, errAutopilotBudgetExhausted)
	})
	job := &autopilotJob{Topic: "Редкая тема", TopicKey: autopilotTopicKey("Редкая тема"), Checkpoint: []byte(`{}`)}
	if _, err := a.autopilotChooseQuery(ctx, job); err == nil {
		t.Fatal("expected budget error")
	}
	if gates == 0 || jx.Int(jx.Unmarshal(job.Checkpoint), "query_attempted_at") == 0 {
		t.Fatal("model attempt lost on budget failure")
	}
	before := gates
	next := llm.WithCallGate(context.Background(), func(context.Context, llm.Target) error {
		gates++
		return errAutopilotBudgetExhausted
	})
	if _, err := a.autopilotChooseQuery(next, job); err != nil || gates != before {
		t.Fatalf("generation retried during backoff: gates=%d err=%v", gates, err)
	}
}

func TestAutopilotIndexReusesGeneratedQueries(t *testing.T) {
	job := &autopilotJob{Topic: "Новости о морских судах без рекламы", Checkpoint: jx.Marshal(jx.M{
		"query_turn": 2, "query_plan_version": 2, "generated_queries": []string{"судостроение", "морские суда", "shipbuilding", "maritime vessels"},
	})}
	got := publicInventoryTerms(job.Topic, autopilotInventoryVariants(job, "морские суда"))
	want := []string{job.Topic, "морские суда", "shipbuilding", "maritime vessels"}
	if !jx.Equal(got, want) {
		t.Fatalf("variants=%v want %v", got, want)
	}
	job.Checkpoint = nil
	if got := publicInventoryTerms(job.Topic, autopilotInventoryVariants(job, "")); !jx.Equal(got, []string{job.Topic}) {
		t.Fatalf("empty checkpoint changed intent: %v", got)
	}
}

func TestAutopilotRefinedQueryFallbackWithoutModel(t *testing.T) {
	a := taxonomyTestUser().App
	a.LLM = nil
	query := "Робототехника ? без рекламы"
	job := &autopilotJob{Topic: query, TopicKey: autopilotTopicKey(query)}
	if got := publicInventoryTerms(query, autopilotInventoryVariants(job, "")); !jx.Equal(got, []string{query, "Робототехника"}) {
		t.Fatalf("first prepare pass lost subject: %v", got)
	}
	for _, want := range []string{"робототехника без рекламы", "робототехника", "робототехника без рекламы"} {
		got, err := a.autopilotChooseQuery(context.Background(), job)
		if err != nil || got != want {
			t.Fatalf("fallback rotation got %q, want %q: %v", got, want, err)
		}
		if job.Topic != query || job.TopicKey != autopilotTopicKey(query) {
			t.Fatal("search hint changed editorial identity")
		}
	}
	// The longer compound intent cannot fit the directory query cap.
	// Retain the explicit technical subject instead of an unbounded query.
	long := "C++ ? " + strings.Repeat("подробное уточнение ", 12)
	longJob := &autopilotJob{Topic: long, TopicKey: autopilotTopicKey(long)}
	if got, err := a.autopilotChooseQuery(context.Background(), longJob); err != nil || got != "c++" {
		t.Fatalf("long intent fallback got %q: %v", got, err)
	}
}

func TestAutopilotIndexReusesExactProfileBeforePlanning(t *testing.T) {
	job := &autopilotJob{Topic: "Судостроение ? без рекламы"}
	profile := &TopicProfile{Queries: []string{"морские суда", "shipbuilding", "maritime engineering"}}
	got := publicInventoryTerms(job.Topic, autopilotInventoryVariants(job, "", profile))
	want := []string{job.Topic, "shipbuilding", "maritime engineering", "морские суда"}
	if !jx.Equal(got, want) {
		t.Fatalf("cold inventory variants=%v want=%v", got, want)
	}
}

func TestAutopilotPublicSearchUsesExistingEnglishWithoutChangingCurrentQuery(t *testing.T) {
	query := "робототехника"
	plan := autopilotPublicPostQueryPlan(query, "автономные машины", "robotics", "autonomous robots")
	if !jx.Equal(plan.RU, []string{query}) || !jx.Equal(plan.EN, []string{"robotics"}) {
		t.Fatalf("stored translation did not enable Lemmy: %+v", plan)
	}
	if got := autopilotPublicPostQueryPlan(query, "автономные машины"); len(got.EN) != 0 {
		t.Fatalf("invented English search hint: %+v", got)
	}
	if got := autopilotPublicPostQueryPlan("C++", "robotics"); !jx.Equal(got.EN, []string{"C++"}) {
		t.Fatalf("current English query replaced: %+v", got)
	}
}
