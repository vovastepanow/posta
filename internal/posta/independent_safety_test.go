package posta

import (
	"testing"

	"posta/internal/jx"
)

func TestSafetyIndependentOfLegacyLabels(t *testing.T) {
	a := &App{}
	post := jx.M{"tags": []string{"animals", "science", "business", "adult.erotic", "shock.violence"}}
	if !a.ContentIsAdult(post) || !sourceReviewSensitive(post) {
		t.Fatal("late safety labels disappeared behind thematic labels")
	}
	if got := contentSafetyLabels(post["tags"]); len(got) != 2 || !contains(got, "adult") || !contains(got, "shock") {
		t.Fatalf("unexpected safety flags: %v", got)
	}
	if !a.ContentIsAdult(jx.M{"safety": []string{"lewd_humor"}}) {
		t.Fatal("independent model safety flag ignored")
	}
}

func TestSourceHashtagsPreserveLiteralTerms(t *testing.T) {
	got := PostSourceHashtags(jx.M{"text": "#CSharp #newlocaltag #CSharp"})
	if len(got) != 2 || got[0] != "csharp" || got[1] != "newlocaltag" {
		t.Fatalf("literal source hashtags lost: %v", got)
	}
}
