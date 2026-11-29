package posta

import (
	"errors"
	"slices"
	"testing"
	"time"
)

func TestRSSGetRedirectsSharesBoundedFetchOptions(t *testing.T) {
	opts := FetchOpts{MaxBytes: 123, Timeout: time.Second, UserAgent: "fixture"}
	var seen []string
	got := rssGetRedirects("https://example.org/a", opts, func(raw string, o FetchOpts) (FetchResult, error) {
		seen = append(seen, raw)
		if o.MaxBytes != opts.MaxBytes || o.Timeout != opts.Timeout || o.UserAgent != opts.UserAgent {
			t.Fatalf("options changed on redirect: %+v", o)
		}
		switch len(seen) {
		case 1:
			return FetchResult{Status: 301, Location: "/b"}, nil
		case 2:
			return FetchResult{Status: 307, Location: "https://example.net/final"}, nil
		default:
			return FetchResult{Status: 200, OK: true}, nil
		}
	})
	if !got.OK || got.URL != "https://example.net/final" ||
		!slices.Equal(seen, []string{"https://example.org/a", "https://example.org/b", "https://example.net/final"}) {
		t.Fatalf("result=%+v requests=%v", got, seen)
	}

	calls := 0
	got = rssGetRedirects("https://example.org/loop", opts, func(raw string, o FetchOpts) (FetchResult, error) {
		calls++
		return FetchResult{Status: 302, Location: raw}, nil
	})
	if calls != 4 || got.OK || got.Error == "" {
		t.Fatalf("redirect limit failed: calls=%d result=%+v", calls, got)
	}
	got = rssGetRedirects("https://example.org/a", opts, func(raw string, o FetchOpts) (FetchResult, error) {
		return FetchResult{}, errors.New("budget exhausted")
	})
	if got.OK || got.Error != "budget exhausted" || got.URL != "https://example.org/a" {
		t.Fatalf("fetch error not preserved: %+v", got)
	}
}
