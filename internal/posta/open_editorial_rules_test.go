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

func TestOpenEditorialSchemasDoNotExposeTaxonomy(t *testing.T) {
	u := &U{App: &App{DB: &db.DB{}}}
	for _, topic := range []string{"Мемы", "Бизнес", "C++ для начинающих"} {
		vision := u.contentAnalysisSchemaForTopic(topic, topic)
		batch := u.textBatchSchemaForTopic(topic, topic)
		row := jx.Map(jx.Map(jx.Map(batch, "properties"), "items"), "items")
		for _, schema := range []jx.M{vision, row} {
			props := jx.Map(schema, "properties")
			for _, key := range []string{"tags", "meme_kind", "joke"} {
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
