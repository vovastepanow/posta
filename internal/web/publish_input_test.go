package web

import (
	"slices"
	"testing"

	"posta/internal/jx"
)

func TestPublishOptionalObject(t *testing.T) {
	for _, value := range []any{nil, ""} {
		if got, err := publishOptionalObject(value, "bad"); got != nil || err != nil {
			t.Fatalf("absent object: %v %v", got, err)
		}
	}
	for _, value := range []any{`{"with_content":true}`, jx.M{"with_content": true}} {
		if got, err := publishOptionalObject(value, "bad"); err != nil || !jx.Bool(got, "with_content") {
			t.Fatalf("valid object: %v %v", got, err)
		}
	}
	for _, value := range []string{"{", "null", "[]"} {
		if got, err := publishOptionalObject(value, "bad"); got != nil || err == nil {
			t.Fatalf("invalid object accepted: %q %v %v", value, got, err)
		}
	}
}

func TestPublishMediaKindsPreservesOrder(t *testing.T) {
	got := publishMediaKinds([]jx.M{{"kind": "video"}, {"kind": "image"}, {"kind": "video"}})
	if !slices.Equal(got, []string{"video", "image", "video"}) {
		t.Fatalf("kinds=%v", got)
	}
}
