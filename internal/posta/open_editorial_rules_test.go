package posta

import (
	"strings"
	"testing"

	"posta/internal/db"
	"posta/internal/jx"
)

func TestOpenEditorialRuleAndSafetyLabels(t *testing.T) {
	for _, term := range []string{"topic_match", "исключения", "доказательства", "не является мемом", "не является инструкцией"} {
		if !strings.Contains(openEditorialRule, term) {
			t.Fatalf("missing requirement %q", term)
		}
	}
	a := jx.M{"relevance": 94, "topic_match": true, "advertising": false, "tags_classification_pending": true, "tags_classification_reason": "model_unavailable"}
	finishOpenContentLabels(a, []string{"adult"})
	if jx.Int(a, "relevance") != 94 || jx.Bool(a, "tags_classification_pending") || a["tags_classification_reason"] != nil || !contains(jx.ToStrs(a["tags"]), "adult") {
		t.Fatalf("editorial or safety decision lost: %v", a)
	}
}

func TestSMMEditorialGuidanceIsLimitedToTheBroadIntent(t *testing.T) {
	u := &U{App: &App{DB: &db.DB{}}}
	if !strings.Contains(u.relevanceRule("SMM и блогинг"), "Общая реклама") {
		t.Fatal("SMM judge lacks the observed neighboring-topic distinction")
	}
	if strings.Contains(u.relevanceRule("Личные истории блогеров"), "Общая реклама") {
		t.Fatal("specific personal-story intent was replaced by the broad SMM guidance")
	}
}

func TestOpenEditorialSchemasDoNotExposeTaxonomy(t *testing.T) {
	u := &U{App: &App{DB: &db.DB{}}}
	for _, topic := range []string{"Мемы", "Бизнес", "C++ для начинающих"} {
		vision := u.contentAnalysisSchemaForTopic(topic, topic)
		batch := u.textBatchSchemaForTopic(topic, topic)
		row := jx.Map(jx.Map(jx.Map(batch, "properties"), "items"), "items")
		for _, schema := range []jx.M{vision, row} {
			props := jx.Map(schema, "properties")
			for _, key := range []string{"tags", "meme_kind", "joke", "query_match"} {
				if props[key] != nil || contains(jx.Strs(schema, "required"), key) {
					t.Fatalf("%s: obsolete field %s in %v", topic, key, schema)
				}
			}
			for _, key := range []string{"safety", "topic_match", "advertising", "interest", "practical_value", "specificity"} {
				if props[key] == nil {
					t.Fatalf("%s: missing %s", topic, key)
				}
			}
		}
	}
}

func TestOpenEditorialJudgesFullIntentOnce(t *testing.T) {
	u := &U{App: &App{DB: &db.DB{}}}
	topic := "C++ ? без рекламы"
	if u.editorialRefinement(topic) != "" || !strings.Contains(openEditorialRule, "без рекламы") {
		t.Fatal("negative constraints treated as a second subject")
	}
	raw := jx.M{"relevance": 94, "topic_match": true, "advertising": false, "safety": []any{}, "evidence": "Разбор шаблонов C++", "format": "photo"}
	for _, queryScore := range []any{nil, 0} {
		raw["query_match"] = queryScore
		for _, got := range []Analysis{
			u.finishAnalysis(raw, topic, "без рекламы", false, nil, false, "test"),
			u.finishTextAnalysis(raw, topic, "test"),
		} {
			if jx.Int(got, "relevance") != 94 {
				t.Fatalf("valid full-intent verdict capped by obsolete field: %v", got)
			}
		}
	}
	raw["topic_match"] = false
	for _, got := range []Analysis{
		u.finishAnalysis(raw, topic, "", false, nil, false, "test"),
		u.finishTextAnalysis(raw, topic, "test"),
	} {
		if jx.Int(got, "relevance") > 30 {
			t.Fatalf("explicit failed condition accepted: %v", got)
		}
	}
	if got := u.sourceQueryRule(topic); got != "" {
		t.Fatalf("source review still asks for second subject: %q", got)
	}
}
