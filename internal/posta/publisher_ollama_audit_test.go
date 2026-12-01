package posta

import (
	"posta/internal/jx"
	"testing"
)

func TestCompactPublisherEvidencePreservesPostIndexes(t *testing.T) {
	docs := []jx.M{{"id": 7, "posts": []string{"post a", "post b", "post c"}}}
	rows, err := publisherDecodeCompact(jx.M{"7": jx.M{"topic": []any{true, true, false}, "query": []any{false, true, false}, "uncertain": false}}, docs)
	if err != nil || len(rows) != 1 || jx.Int(rows[0], "id") != 7 {
		t.Fatal(rows, err)
	}
	matches, direct := jx.List(rows[0], "matching_posts"), jx.List(rows[0], "direct_matching_posts")
	if len(matches) != 2 || jx.ToInt(matches[1]) != 1 || len(direct) != 1 || jx.ToInt(direct[0]) != 1 {
		t.Fatal("wrong source/post mapping", rows)
	}
	for _, bad := range []jx.M{
		{},
		{"7": jx.M{"topic": []any{true}, "query": []any{true}, "uncertain": false}},
		{"7": jx.M{"topic": []any{false, true, false}, "query": []any{true, true, false}, "uncertain": false}},
		{"7": jx.M{"topic": []any{true, true, false}, "query": []any{false, true, false}, "uncertain": "false"}},
	} {
		if _, err := publisherDecodeCompact(bad, docs); err == nil {
			t.Fatalf("accepted inconsistent model response: %#v", bad)
		}
	}
}
