package posta

import (
	"testing"

	"posta/internal/jx"
)

func TestLocalVisualModelIdentity(t *testing.T) {
	if localVisualModelID("/models/embeddinggemma") != "" || localVisualModelID("0123456789012345678901234567890123456789") != "" {
		t.Fatal("unversioned or relative model accepted")
	}
	if localVisualModelID("/models/0123456789012345678901234567890123456789") == "" {
		t.Fatal("immutable model snapshot rejected")
	}
}

func TestPublicVisualSingleImage(t *testing.T) {
	post := jx.M{"image":"https://example.org/a.jpg"}
	if !publicVisualSingleImage(post) {
		t.Fatal("standalone public image rejected")
	}
	for _, extra := range []jx.M{
		{"audio_declared":true},
		{"video":"https://example.org/a.mp4"},
		{"media_incomplete":true},
		{"source_sensitive":true},
		{"images":[]any{"https://example.org/a.jpg","https://example.org/b.jpg"}},
		{"image":"https://example.org/a.jpg?token=private"},
	} {
		if publicVisualSingleImage(jx.Merge(post,extra)) {
			t.Fatalf("incomplete or unsupported media accepted: %v",extra)
		}
	}
}
