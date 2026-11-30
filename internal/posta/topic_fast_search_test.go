package posta

import (
	"slices"
	"strings"
	"testing"

	"posta/internal/db"
	"posta/internal/jx"
)

func TestShouldFastTopicSearch(t *testing.T) {
	tests := []struct {
		name              string
		hasQuery, enabled bool
		restricted        bool
		sources, minimum  int
		available, target int
		want              bool
	}{
		{"new public topic", false, true, false, 0, 3, 0, 20, true},
		{"some sources still missing", false, true, false, 2, 3, 5, 20, true},
		{"enough sources but empty pool", false, true, false, 3, 3, 0, 20, true},
		{"enough sources and a healthy buffer", false, true, false, 3, 3, 12, 20, false},
		{"many sources but few viable posts", false, true, false, 10, 3, 2, 20, true},
		{"full pool", false, true, false, 0, 3, 20, 20, false},
		{"private topic", false, true, true, 0, 3, 0, 20, false},
		{"discovery disabled", false, false, false, 0, 3, 0, 20, false},
		{"explicit search uses its own pipeline", true, true, false, 0, 3, 0, 20, false},
		{"invalid target", false, true, false, 0, 3, 0, 0, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := shouldFastTopicSearch(tt.hasQuery, tt.enabled, tt.restricted, tt.sources, tt.minimum, tt.available, tt.target)
			if got != tt.want {
				t.Fatalf("shouldFastTopicSearch(%+v) = %v, want %v", tt, got, tt.want)
			}
		})
	}
}

func TestTagFastTopicResults(t *testing.T) {
	posts := map[string][]jx.M{
		"rss": {
			{"url": "https://example.org/post/1"},
			{"url": "https://example.org/post/2", "found_by": "publisher search"},
		},
	}
	tagFastTopicResults(posts, "SMM")
	if jx.Str(posts["rss"][0], "found_by") == "" {
		t.Fatal("untagged search result cannot suggest its source")
	}
	if got := jx.Str(posts["rss"][1], "found_by"); got != "publisher search" {
		t.Fatalf("existing search origin overwritten: %q", got)
	}
}

func TestTopicFastQueryPlanPreservesExactVocabulary(t *testing.T) {
	profile := &TopicProfile{Queries: []string{"C++ templates", "C++ concepts"}}
	plan := topicFastQueryPlan(QueryPlan{RU: []string{"C++ без рекламы", "C++ programming"}}, profile)
	if !slices.Contains(plan.RU, "C++ templates") || !slices.Contains(plan.RU, "C++ concepts") {
		t.Fatalf("generated profile terms missing: %v", plan.RU)
	}
	if plan.RU[0] != "C++ без рекламы" {
		t.Fatalf("original query no longer searched first: %v", plan.RU)
	}
	if got := topicFastQueryPlan(QueryPlan{RU: []string{"cats"}}, nil); len(got.RU) != 1 {
		t.Fatalf("unknown request should keep existing plan: %v", got.RU)
	}
}

func TestLiteralPostSearchCandidatesWithoutProfile(t *testing.T) {
	for _, query := range []string{"C", "C#", "C++", "мемы про котов без текста"} {
		if got := literalPostSearchCandidates(query, nil); !slices.Equal(got, []string{query}) {
			t.Fatalf("literal cold start lost %q: %v", query, got)
		}
	}
	profile := &TopicProfile{Queries: []string{"C#", "c#", "C++"}}
	if got := literalPostSearchCandidates("C#", profile); !slices.Equal(got, []string{"C#", "C++"}) {
		t.Fatalf("distinct punctuation or deduplication lost: %v", got)
	}
}

func TestLiteralSearchKeepsFullCompoundIntent(t *testing.T) {
	intent := strings.Repeat("a", 160) + " + " + strings.Repeat("b", 150) + " ? C++"
	queries := literalPostSearchCandidates(intent, nil)
	if len(queries) != 1 || queries[0] != intent {
		t.Fatalf("post search truncated compound intent: %v", queries)
	}
	terms := publicInventoryTerms(intent, nil)
	if len(terms) != 1 || terms[0] != intent {
		t.Fatalf("inventory truncated compound intent: %v", terms)
	}
}

func TestTopicInventoryVariantsKeepLiteralAndTranslations(t *testing.T) {
	query := "Новости робототехники без рекламы"
	profile := &TopicProfile{Queries: []string{"робототехника", "автономные машины"}}
	plan := QueryPlan{RU: []string{query, "роботы"}, EN: []string{"robots", "autonomous vehicles"}}
	got := publicInventoryTerms(query, topicInventoryVariants(query, plan, profile))
	want := []string{query, "robots", "autonomous vehicles", "робототехника"}
	if !slices.Equal(got, want) {
		t.Fatalf("inventory terms = %v, want %v", got, want)
	}
	got = publicInventoryTerms(query, topicInventoryVariants(query, QueryPlan{}, profile))
	if !slices.Equal(got, []string{query, "робототехника", "автономные машины"}) {
		t.Fatalf("existing hints lost when planner unavailable: %v", got)
	}
	got = publicInventoryTerms(query, topicInventoryVariants(query, QueryPlan{}, nil))
	if !slices.Equal(got, []string{query}) {
		t.Fatalf("cold start changed literal intent: %v", got)
	}
}

func TestTopicFastQueryPlanRoutesStoredTranslations(t *testing.T) {
	query := "Робототехника ? без рекламы"
	profile := &TopicProfile{Queries: []string{"робототехника", "автономные машины", "robotics", "autonomous robots"}}
	plan := topicFastQueryPlan(queryPlanFallbackForMode(query, true), profile)
	if !slices.Equal(plan.EN, []string{"robotics", "autonomous robots"}) {
		t.Fatalf("stored English alternatives not routed: %v", plan.EN)
	}
	if plan.RU[0] != query || len(plan.Must) != 0 {
		t.Fatalf("full intent lost or fallback became a keyword veto: %+v", plan)
	}
	got := publicInventoryTerms(query, topicInventoryVariants(query, QueryPlan{}, profile))
	if !slices.Contains(got, "robotics") || !slices.Contains(got, "автономные машины") && !slices.Contains(got, "робототехника") {
		t.Fatalf("bilingual fallback lost an entire language: %v", got)
	}
	u := taxonomyTestUser()
	u.LLM = nil
	if p := u.QuerySearchPlan(query, query); len(p.RU) == 0 || p.RU[0] != query {
		t.Fatalf("nil model lost query: %+v", p)
	}
}

func TestCollectorTopicSearchPlanWithoutNativeSearch(t *testing.T) {
	u := taxonomyTestUser()
	u.DB = &db.DB{} // enable production open-profile mode without a model or DB call
	query := "Робототехника + C++ ? без рекламы"
	got, plan := u.collectorTopicSearchPlan(query, false)
	if got != query || len(plan.RU) == 0 || plan.RU[0] != query {
		t.Fatalf("index-only collection lost the original query: %q %+v", got, plan)
	}
	if !slices.Contains(plan.RU, "Робототехника") || !slices.Contains(plan.RU, "C++") {
		t.Fatalf("index-only collection lost subject fallback: %+v", plan)
	}
	if len(plan.Must) != 0 || slices.Contains(plan.RU, "без рекламы") {
		t.Fatalf("index-only collection introduced an exclusion as a search term: %+v", plan)
	}
}

func TestOrdinaryPostSearchUsesExplicitSubjectWithoutModel(t *testing.T) {
	query := "Робототехника + C++ ? без рекламы"
	got := ordinaryPostSearchCandidates(query, nil)
	if len(got) == 0 || got[0] != query || !slices.Contains(got, "Робототехника") || !slices.Contains(got, "C++") || slices.Contains(got, "без рекламы") {
		t.Fatalf("ordinary search lost subject or searched exclusion alone: %v", got)
	}
}
