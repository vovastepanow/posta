package posta

import (
	"context"
	"errors"
	"testing"
)

func TestPublicSearchRespectsCancelledWorker(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	u := (&App{}).User(ctx, "", nil)
	if _, err := u.searchGetJSON("https://example.invalid/"); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled search reached a different context: %v", err)
	}
}

func TestPublicSearchRoutesIncludeBlueskyAndRutube(t *testing.T) {
	seen := map[string]bool{}
	for _, b := range searchBackends() {
		seen[b.Name] = true
		if b.Name == "Bluesky" {
			terms := b.Terms(QueryPlan{RU: []string{"маркетинг"}, EN: []string{"marketing"}})
			if len(terms) != 2 || b.Platform != PlatformRSS || b.Tunable != "search_bluesky" {
				t.Fatalf("incorrect Bluesky route: %v", terms)
			}
		}
	}
	if !seen["Bluesky"] || !seen["Rutube"] || searchBackendResultStatus("Rutube", nil, nil) != "empty" {
		t.Fatal("public search route missing")
	}
}
