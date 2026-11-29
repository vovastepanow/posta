package posta

import (
	"slices"
	"testing"

	"posta/internal/jx"
)

func TestRemovedMediaURLsDeduplicatesAndRespectsRemainingReferences(t *testing.T) {
	before := []jx.M{
		{"image_local": "a", "gallery": []jx.M{{"image_local": "a"}, {"video_local": "b"}, {"image_local": "c"}}},
		{"image_local": "a", "video_local": "d"},
	}
	after := []jx.M{{"gallery": []jx.M{{"video_local": "b"}, {"image_local": "c"}}}}
	if got := removedMediaURLs(before, after); !slices.Equal(got, []string{"a", "d"}) {
		t.Fatalf("removed=%v", got)
	}
	if got := removedMediaURLs(before, before); len(got) != 0 {
		t.Fatalf("unchanged media selected for removal: %v", got)
	}
}
