package posta

import (
	"context"
	"posta/internal/jx"
	"posta/internal/llm"
	"testing"
)

func TestUnavailableLabelsPreserveRelevanceAndMandatorySafety(t *testing.T) {
	u := taxonomyTestUser()
	u.Ctx = context.Background()
	u.LLM = llm.NewRouter(llm.NewOllama("http://127.0.0.1:1"), llm.NewOpenRouter("http://127.0.0.1:1", "test", "", ""))
	u.LLM.LoadSettings = func() llm.Settings {
		s := llm.Preset("free")
		s.Roles[llm.RoleClassify] = llm.RoleConfig{Primary: llm.Off, Fallback: llm.Off}
		return s
	}
	result := jx.M{"relevance": 92, "description": "Публикация о налогах", "tags": []string{"finance.taxes"}}
	u.applyContentClassification(result, "", "Как оформить налоговый вычет", false)
	if jx.Bool(result, "tags_classification_pending") || jx.Int(result, "relevance") != 92 {
		t.Fatal(result)
	}
	if len(jx.ToStrs(result["tags"])) != 0 {
		t.Fatal("accepted unconfirmed topic", result)
	}
	saved := analysisRecord(result, jx.M{}, "Налоги", "text")
	if jx.Bool(saved, "tags_classification_pending") || jx.Str(saved, "tags_classification_reason") != "" {
		t.Fatal("obsolete pending state persisted", saved)
	}
	result["tags"] = []string{"finance.taxes", "adult"}
	u.applyContentClassification(result, "", "sensitive text", false)
	if !jx.Equal(result["tags"], []string{"adult"}) || !u.ContentIsAdult(result) {
		t.Fatal("lost sensitive safety label", result)
	}
}
