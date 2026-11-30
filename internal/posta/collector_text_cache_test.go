package posta

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"posta/internal/db"
	"posta/internal/jx"
	"posta/internal/llm"
)

func TestTextVerdictKeySeparatesScopeAndEvidence(t *testing.T) {
	key := textVerdictKey("", "full", "prompt", "text", "models")
	for _, other := range []string{
		textVerdictKey("owner:a", "full", "prompt", "text", "models"),
		textVerdictKey("", "caption", "prompt", "text", "models"),
		textVerdictKey("", "full", "new prompt", "text", "models"),
		textVerdictKey("", "full", "prompt", "other text", "models"),
		textVerdictKey("", "full", "prompt", "text", "other models"),
	} {
		if key == other {
			t.Fatal("different text verdict input reused cache")
		}
	}
}

func TestVisionCacheSeparatesPosterAndStoryboard(t *testing.T) {
	key := visionEvidenceKey("post", "prompt", "model", [][]byte{[]byte("poster")})
	for _, other := range []string{
		visionEvidenceKey("post", "prompt", "model", [][]byte{[]byte("different poster")}),
		visionEvidenceKey("post", "prompt", "model", [][]byte{[]byte("poster"), []byte("frame")}),
		visionEvidenceKey("post", "new prompt", "model", [][]byte{[]byte("poster")}),
		visionEvidenceKey("post", "prompt", "new model", [][]byte{[]byte("poster")}),
	} {
		if key == other {
			t.Fatal("changed visual input reused a verdict")
		}
	}
}

func TestCollectorTextCacheReusesPublicVerdictsPostgres(t *testing.T) {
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
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/chat/completions" {
			// Model metadata lookup is not an inference.
			json.NewEncoder(w).Encode(jx.M{"data": []any{}})
			return
		}
		calls.Add(1)
		answer := `{"items":[{"index":0,"relevance":90,"advertising":false,"topic_match":true,"evidence":"Пример расчёта налогов","description":"Расчёт налогов","safety":[]}]}`
		json.NewEncoder(w).Encode(jx.M{"choices": []jx.M{{"message": jx.M{"content": answer}}}})
	}))
	defer srv.Close()
	u := taxonomyTestUser()
	u.Ctx, u.DB, u.Mem = ctx, d, NewMemCache(100)
	u.ID = randHex(16)
	u.LLM = llm.NewRouter(llm.NewOllama("http://127.0.0.1:1"), llm.NewOpenRouter(srv.URL, "test", "", ""))
	u.LLM.LoadSettings = func() llm.Settings { return llm.Preset("free") }
	topic := "Бизнес"
	text := "Пример расчёта налогов " + randHex(16)
	h := EmptyHistory()
	source := "rss:https://example.org/" + randHex(8)
	item := jx.M{"source_key": source, "url": "https://example.org/" + randHex(8), "text": text, "text_post": true}
	if u.collectorPublicEvidence(item, topic) {
		t.Fatal("unverified source was treated as public")
	}
	post := CandidatePostKey(item)
	if _, err := d.Pool.Exec(ctx, `INSERT INTO public_posts(source_key,post_key,platform,data,first_seen,last_seen) VALUES($1,$2,$3,$4,$5,$5)`, source, post, PlatformRSS, jx.Marshal(item), now()); err != nil {
		t.Fatal(err)
	}
	defer d.Pool.Exec(ctx, `DELETE FROM public_posts WHERE source_key=$1 AND post_key=$2`, source, post)
	if !u.collectorPublicEvidence(item, topic) || u.collectorPublicEvidence(jx.Merge(item, jx.M{"text": "edited"}), topic) {
		t.Fatal("public provenance was not checked against catalog evidence")
	}
	key := u.collectorTextKey(text, topic, h, false, false, !u.collectorPublicEvidence(item, topic))
	defer d.Pool.Exec(ctx, `DELETE FROM analysis_cache WHERE key=$1`, key)
	result := u.cachedCollectorTextBatch([]string{text, text}, topic, h, false, false, !u.collectorPublicEvidence(item, topic))
	if len(result) != 2 || result[0] == nil || result[1] == nil || calls.Load() != 1 {
		t.Fatalf("identical texts not deduplicated: calls=%d results=%v", calls.Load(), result)
	}
	result[0]["relevance"] = 0
	if jx.Int(result[1], "relevance") != 90 {
		t.Fatal("result maps share mutable state")
	}
	u.ID = randHex(16)
	if got := u.cachedCollectorTextBatch([]string{text}, topic, h, false, false, !u.collectorPublicEvidence(item, topic)); got[0] == nil || jx.Int(got[0], "relevance") != 90 || calls.Load() != 1 {
		t.Fatalf("same public text was analyzed again: calls=%d result=%v", calls.Load(), got)
	}
	ownerKey := u.collectorTextKey(text, topic, h, false, false, true)
	privateKey := u.collectorTextKey(text, topic, h, true, false, false)
	u.ID = randHex(16)
	if ownerKey == u.collectorTextKey(text, topic, h, false, false, true) || ownerKey == key {
		t.Fatal("unverified source verdict is not owner scoped")
	}
	if privateKey == u.collectorTextKey(text, topic, h, true, false, false) || privateKey == key {
		t.Fatal("private verdict is not owner scoped")
	}
	if got := u.readAnalysisCache([]string{privateKey}); got[privateKey] != nil {
		t.Fatal("private read reused public cache")
	}
}

func TestPublicEvidenceRequiresSamePostAndContent(t *testing.T) {
	item := jx.M{"source_key": "rss:https://example.org/feed", "url": "https://example.org/1", "text": "Public article", "text_post": true}
	if !publicEvidenceMatches(item, jx.Merge(item, jx.M{"views": 500})) {
		t.Fatal("engagement refresh invalidated identical evidence")
	}
	for _, stored := range []jx.M{
		jx.Merge(item, jx.M{"text": "Edited article"}),
		jx.Merge(item, jx.M{"url": "https://example.org/2"}),
		jx.Merge(item, jx.M{"source_key": "own:private"}),
		jx.Merge(item, jx.M{"source_sensitive": true}),
		jx.Merge(item, jx.M{"video": "https://example.org/1.mp4"}),
		jx.Merge(item, jx.M{"audio": "https://example.org/1.mp3"}),
		jx.Merge(item, jx.M{"video_page": "https://example.org/video/2"}),
		jx.Merge(item, jx.M{"media_incomplete": true}),
		jx.Merge(item, jx.M{"attachment_recovered": true}),
		jx.Merge(item, jx.M{"source_attachments": []jx.M{{"kind":"photo","url":"https://example.org/2.jpg"}}}),
	} {
		if publicEvidenceMatches(item, stored) {
			t.Fatal("non-identical or sensitive catalog entry authorized shared cache")
		}
	}
}

func TestIncompleteCurrentRevisionCannotAuthorizePublicEvidence(t *testing.T) {
	item := jx.M{"source_key":"rss:https://example.org/feed","url":"https://example.org/1","text":"Public article","text_post":true}
	if publicEvidenceMatches(jx.Merge(item,jx.M{"text_incomplete":true}),item) {
		t.Fatal("partial current revision reused public evidence")
	}
}

// This exercises the real request and response path, not just key helpers.
// Two literal requests for the same text must have separate model verdicts.
func TestOpenExactQueryTextPipelinePostgres(t *testing.T) {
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
	const positive = "Разбор C++ ? без рекламы"
	const negative = "Разбор C# ? без рекламы"
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/chat/completions" {
			json.NewEncoder(w).Encode(jx.M{"data": []any{}})
			return
		}
		calls.Add(1)
		var body struct {
			Messages []struct {
				Content []struct {
					Text string `json:"text"`
				} `json:"content"`
			} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			http.Error(w, "bad body", http.StatusBadRequest)
			return
		}
		var prompt strings.Builder
		for _, message := range body.Messages {
			for _, content := range message.Content {
				prompt.WriteString(content.Text)
			}
		}
		match := strings.Contains(prompt.String(), positive)
		if match == strings.Contains(prompt.String(), negative) {
			t.Error("model prompt must contain exactly one complete literal request")
			http.Error(w, "bad prompt", http.StatusBadRequest)
			return
		}
		answer := jx.M{"items": []jx.M{{"index": 0, "relevance": 95, "advertising": false, "topic_match": match, "evidence": "Разбор шаблонов C++", "description": "Разбор шаблонов", "safety": []string{}}}}
		json.NewEncoder(w).Encode(jx.M{"choices": []jx.M{{"message": jx.M{"content": string(jx.Marshal(answer))}}}})
	}))
	defer srv.Close()
	u := taxonomyTestUser()
	u.Ctx, u.DB, u.Mem = ctx, d, NewMemCache(100)
	u.ID = randHex(16)
	u.LLM = llm.NewRouter(llm.NewOllama("http://127.0.0.1:1"), llm.NewOpenRouter(srv.URL, "test", "", ""))
	u.LLM.LoadSettings = func() llm.Settings { return llm.Preset("free") }
	text := "Разбор шаблонов C++ на практическом примере " + randHex(16)
	h := EmptyHistory()
	keys := map[string]bool{}
	for _, topic := range []string{positive, negative} {
		key := u.collectorTextKey(text, topic, h, false, true, true)
		if keys[key] {
			t.Fatal("literal verdict cache collision")
		}
		keys[key] = true
		defer d.Pool.Exec(ctx, "DELETE FROM analysis_cache WHERE key=$1", key)
	}
	for i, topic := range []string{positive, negative, positive, negative} {
		got := u.cachedCollectorTextBatch([]string{text}, topic, h, false, true, true)
		if len(got) != 1 || got[0] == nil {
			t.Fatalf("no verdict for %q: %v", topic, got)
		}
		if topic == positive {
			if jx.Int(got[0], "relevance") != 95 || !jx.Bool(got[0], "topic_match") {
				t.Fatalf("matching post rejected: %v", got)
			}
		} else if jx.Int(got[0], "relevance") > 30 || jx.Bool(got[0], "topic_match") {
			t.Fatalf("wrong literal intent accepted: %v", got)
		}
		if want := int32(min(i+1, 2)); calls.Load() != want {
			t.Fatalf("model calls=%d want=%d", calls.Load(), want)
		}
	}
}

// Exercise the uncached path used by source autopilot. A bad quotation in
// a multi-post batch triggers one singleton retry, but a second invented
// quotation remains unknown rather than becoming a negative verdict.
func TestUncachedTextAnalysisRetriesUngroundedQuotationPostgres(t *testing.T) {
	dsn := os.Getenv("POSTA_TEST_PG")
	if dsn == "" {
		t.Skip("requires isolated PostgreSQL for editable prompts")
	}
	ctx := context.Background()
	d, err := db.Open(ctx, dsn)
	if err != nil { t.Fatal(err) }
	defer d.Close()
	if _, err := d.Migrate(ctx); err != nil { t.Fatal(err) }
	var calls atomic.Int32
	srv:=httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
		if r.URL.Path!="/chat/completions" {
			json.NewEncoder(w).Encode(jx.M{"data":[]any{}})
			return
		}
		n:=calls.Add(1)
		var items []jx.M
		if n==1 {
			items=[]jx.M{
				{"index":0,"relevance":94,"advertising":false,"topic_match":true,"evidence":"Измеренный рост выручки","description":"Данные отчёта","safety":[]string{}},
				{"index":1,"relevance":4,"advertising":false,"topic_match":false,"evidence":"Вымышленная цитата","description":"Не относится к теме","safety":[]string{}},
			}
		} else {
			items=[]jx.M{{"index":0,"relevance":4,"advertising":false,"topic_match":false,"evidence":"Другая вымышленная цитата","description":"Не относится к теме","safety":[]string{}}}
		}
		json.NewEncoder(w).Encode(jx.M{"choices":[]jx.M{{"message":jx.M{"content":string(jx.Marshal(jx.M{"items":items}))}}}})
	}))
	defer srv.Close()
	u:=taxonomyTestUser()
	u.Ctx, u.DB, u.Mem = ctx, d, NewMemCache(100)
	u.LLM=llm.NewRouter(llm.NewOllama("http://127.0.0.1:1"),llm.NewOpenRouter(srv.URL,"test","",""))
	u.LLM.LoadSettings=func()llm.Settings{return llm.Preset("free")}
	out,err:=u.analyzeTextBatch([]string{"Измеренный рост выручки по квартальному отчёту","Второй материал о подготовке бюджета"},"Бизнес",EmptyHistory(),false,false)
	if err!=nil || len(out)!=2 || out[0]==nil || jx.Int(out[0],"relevance")!=94 || out[1]!=nil || calls.Load()!=2 {
		t.Fatalf("ungrounded verdict not isolated: calls=%d result=%v err=%v",calls.Load(),out,err)
	}
}

func TestQueryPlanProviderRetryPostgres(t *testing.T) {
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
	var calls atomic.Int32
	var ready atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/chat/completions" {
			json.NewEncoder(w).Encode(jx.M{"data": []any{}})
			return
		}
		calls.Add(1)
		answer := "invalid JSON"
		if ready.Load() {
			answer = string(jx.Marshal(jx.M{"ru": []string{"шаблоны C++"}, "en": []string{"C++ templates"}, "hashtags": []string{}, "must": []string{}}))
		}
		json.NewEncoder(w).Encode(jx.M{"choices": []jx.M{{"message": jx.M{"content": answer}}}})
	}))
	defer srv.Close()
	u := taxonomyTestUser()
	u.Ctx, u.DB, u.Mem = ctx, d, NewMemCache(100)
	u.ID = randHex(16)
	u.LLM = llm.NewRouter(llm.NewOllama("http://127.0.0.1:1"), llm.NewOpenRouter(srv.URL, "test", "", ""))
	u.LLM.LoadSettings = func() llm.Settings { return llm.Preset("free") }
	query := "C++ ? без рекламы"
	keyFor := func(q string) string {
		settings := u.LLM.Settings()
		private := u.TopicIsRestricted(q)
		return queryScoreCacheKey("plan", u.ID, u.queryPlanPrompt(q, q), string(jx.Marshal([]any{settings.Roles[llm.RoleSmart], settings.FastOnly, private})), "", "")
	}
	key := keyFor(query)
	defer d.Pool.Exec(ctx, "DELETE FROM cache WHERE key=$1 OR key=$2", key, key+":retry")
	got := u.QuerySearchPlan(query, query)
	if len(got.RU) == 0 || got.RU[0] != query || len(got.Must) != 0 {
		t.Fatalf("provider failure lost literal fallback: %+v", got)
	}
	before := calls.Load()
	if before == 0 {
		t.Fatal("provider was not called")
	}
	var success QueryPlan
	if u.CacheGet(ctx, key, &success) {
		t.Fatal("failed plan cached as success")
	}
	ready.Store(true)
	got = u.QuerySearchPlan(query, query)
	if calls.Load() != before || got.RU[0] != query {
		t.Fatal("retry marker did not suppress a repeated request")
	}
	// A different literal request has an independent retry key.
	other := "C# ? без рекламы"
	otherKey := keyFor(other)
	defer d.Pool.Exec(ctx, "DELETE FROM cache WHERE key=$1 OR key=$2", otherKey, otherKey+":retry")
	u.QuerySearchPlan(other, other)
	if calls.Load() <= before {
		t.Fatal("temporary failure blocked an independent intent")
	}
	before = calls.Load()
	if _, err := d.Pool.Exec(ctx, "UPDATE cache SET expires_at=0 WHERE key=$1", key+":retry"); err != nil {
		t.Fatal(err)
	}
	got = u.QuerySearchPlan(query, query)
	if calls.Load() <= before || len(got.EN) != 1 || got.EN[0] != "C++ templates" || got.RU[0] != query {
		t.Fatalf("expired retry marker prevented recovery: %+v", got)
	}
	before = calls.Load()
	u.QuerySearchPlan(query, query)
	if calls.Load() != before {
		t.Fatal("successful plan was not reused")
	}
}

func TestAuthenticatedSearchCacheIsolationPostgres(t *testing.T) {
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
	query := "cache-isolation-" + randHex(16)
	ownerA, ownerB := randHex(16), randHex(16)
	for _, name := range []string{"Telegram", "VK"} {
		platform := strings.ToLower(name)
		legacyInner := "post_search:" + sha1Short(platform+"|"+query, 20)
		legacyOuter := "search_engine:" + sha1Short(name+"|"+query+"|1", 20)
		app := &App{DB: d, Mem: NewMemCache(100)}
		app.CacheSet(ctx, legacyInner, []jx.M{{"text": "old shared inner answer"}}, postSearchCacheTTL)
		app.CacheSet(ctx, legacyOuter, []jx.M{{"text": "old shared outer answer"}}, postSearchCacheTTL)
		defer d.Pool.Exec(ctx, "DELETE FROM cache WHERE key=$1 OR key=$2", legacyInner, legacyOuter)
		calls := 0
		backend := SearchBackend{Name: name, Platform: platform, Search: func(u *U, q string, _ int) ([]jx.M, bool, error) {
			return u.postSearchCached(platform, q, func() ([]jx.M, bool, error) {
				calls++
				return []jx.M{{"text": u.ID}}, true, nil
			}), true, nil
		}}
		for i, owner := range []string{ownerA, ownerB, ownerA, ownerB} {
			u := &U{App: app, Ctx: ctx, ID: owner}
			posts, status := u.searchBackendCall(backend, query, 1)
			if status != "ok" || len(posts) != 1 || jx.Str(posts[0], "text") != owner {
				t.Fatalf("%s read another owner's or legacy cache: status=%q posts=%v", name, status, posts)
			}
			if calls != min(i+1, 2) {
				t.Fatalf("%s lost owner-local cache reuse: calls=%d", name, calls)
			}
		}
		// Remove only the outer entries. The inner adapter cache must
		// independently isolate users rather than relying on its caller.
		for _, owner := range []string{ownerA, ownerB} {
			outer := searchBackendCacheKey(name, query, 1, false, owner)
			inner := postSearchCacheKey(platform, query, owner)
			if _, err := d.Pool.Exec(ctx, "DELETE FROM cache WHERE key=$1", outer); err != nil {
				t.Fatal(err)
			}
			defer d.Pool.Exec(ctx, "DELETE FROM cache WHERE key=$1 OR key=$2", outer, inner)
			u := &U{App: app, Ctx: ctx, ID: owner}
			posts, status := u.searchBackendCall(backend, query, 1)
			if status != "ok" || len(posts) != 1 || jx.Str(posts[0], "text") != owner || calls != 2 {
				t.Fatalf("%s inner cache failed owner isolation or reuse: %v calls=%d", name, posts, calls)
			}
		}
	}
}
