package posta

import (
	"testing"

	"posta/internal/jx"
)

func TestArticleMetaCachedAndCustomProperties(t *testing.T) {
	page := `<meta content="A &amp; B" property="og:description"><meta name="custom.key" content="custom"><meta property="og:image" content="https://example.org/a.jpg">`
	for property, want := range map[string]string{
		"og:description": "A & B",
		"og:image": "https://example.org/a.jpg",
		"custom.key": "custom",
		"missing": "",
	} {
		if got := articleMeta(page, property); got != want {
			t.Errorf("%s: got %q, want %q", property, got, want)
		}
	}
}

func TestNewsSimilarityAndStableTimestampSort(t *testing.T) {
	if !NewsSimilar([]string{"alpha", "bravo", "charlie", "delta", "echo"}, []string{"alphabet", "bravo", "charlie", "delta", "foxtrot"}) {
		t.Fatal("expected similar stories")
	}
	if NewsSimilar([]string{"alpha", "alpha"}, []string{"bravo"}) || NewsSimilar(nil, nil) {
		t.Fatal("unexpected duplicate stories")
	}
	posts := []jx.M{{"id": "a", "posted_at": 2}, {"id": "b", "posted_at": 3}, {"id": "c", "posted_at": 2}}
	sortByPostedDesc(posts)
	for i, want := range []string{"b", "a", "c"} {
		if got := jx.Str(posts[i], "id"); got != want {
			t.Fatalf("position %d: got %q, want %q", i, got, want)
		}
	}
}
