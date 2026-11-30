package posta

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"posta/internal/jx"
)

func TestSearchEngineCancelsOutstandingBackend(t *testing.T) {
	parent := withAutopilotBudgetTracker(context.Background())
	u := (&App{}).User(parent, "", nil)
	stopped := make(chan error, 1)
	terms := func(QueryPlan) []string { return []string{"one", "two"} }
	backends := []SearchBackend{{Name: "fast", Platform: "fast", Terms: terms}, {Name: "slow", Platform: "slow", Terms: terms}}
	got, counts, statuses := u.searchEngineRunBackends(QueryPlan{}, 0, 100*time.Millisecond, backends, func(worker *U, b SearchBackend, q string, page int) ([]jx.M, string) {
		if b.Name == "fast" {
			return []jx.M{{"text": q}}, "ok"
		}
		<-worker.Ctx.Done()
		stopped <- noteAutopilotBudgetError(worker.Ctx, worker.Ctx.Err())
		return []jx.M{{"text": "late"}}, "ok"
	})
	select {
	case err := <-stopped:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("backend still active")
	}
	if len(got["fast"]) != 2 || counts["fast"] != 2 || statuses["fast"] != "ok" || len(got["slow"]) != 0 || statuses["slow"] != "unavailable" {
		t.Fatalf("unexpected result: %v %v %v", got, counts, statuses)
	}
	if parent.Err() != nil || autopilotBudgetError(parent) != nil {
		t.Fatal("local search timeout cancelled or poisoned the entire cycle")
	}
}

func TestCancelledFetchDoesNotChargeParentGate(t *testing.T) {
	parent := withAutopilotBudgetTracker(context.Background())
	calls := 0
	parent = context.WithValue(parent, autopilotNetworkGateKey{}, func(context.Context) error {
		calls++
		return nil
	})
	capped := withAutopilotSearchFetchCap(parent, 1)
	child, cancel := context.WithCancel(capped)
	cancel()
	gate := capped.Value(autopilotNetworkGateKey{}).(func(context.Context) error)
	if err := gate(child); !errors.Is(err, context.Canceled) || calls != 0 {
		t.Fatalf("cancelled fetch charged: %v %d", err, calls)
	}
	if err := gate(capped); err != nil || calls != 1 {
		t.Fatalf("live fetch blocked: %v %d", err, calls)
	}
}

func TestSearchEnginePartialEmptyIsNotConfirmed(t *testing.T) {
	terms := func(QueryPlan) []string { return []string{"one", "two"} }
	backends := []SearchBackend{{Name: "partial", Platform: "partial", Terms: terms}}
	for _, tc := range []struct {
		name, first, second, want string
	}{
		{"cancelled", "empty", "cancelled", "unavailable"},
		{"failed", "empty", "unavailable", "unavailable"},
		{"unknown", "empty", "unknown", ""},
		{"complete", "empty", "empty", "empty"},
		{"positive", "ok", "cancelled", "ok"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			u := (&App{}).User(context.Background(), "", nil)
			_, _, statuses := u.searchEngineRunBackends(QueryPlan{}, 0, 100*time.Millisecond, backends, func(worker *U, _ SearchBackend, q string, _ int) ([]jx.M, string) {
				if q == "one" {
					if tc.first == "ok" {
						return []jx.M{{"text": "found"}}, "ok"
					}
					return nil, tc.first
				}
				if tc.second == "cancelled" {
					<-worker.Ctx.Done()
					return nil, "unavailable"
				}
				return nil, tc.second
			})
			if got := statuses["partial"]; got != tc.want {
				t.Fatalf("status=%q want %q", got, tc.want)
			}
		})
	}
}

func TestNativeSearchDistinctTermsRotateWithoutLosingPunctuation(t *testing.T) {
	terms := []string{" C++ ", "c++", "", "C#", "C"}
	for off, want := range [][]string{{"C++", "C#"}, {"C#", "C"}, {"C", "C++"}} {
		if got := nativeSearchTerms(terms, off); !slices.Equal(got, want) {
			t.Fatalf("rotation %d = %v want %v", off, got, want)
		}
	}
	u := (&App{}).User(context.Background(), "", nil)
	b := SearchBackend{Name: "dedup", Platform: "dedup", Terms: func(QueryPlan) []string { return []string{"one", "ONE", " one "} }}
	calls := 0
	_, _, statuses := u.searchEngineRunBackends(QueryPlan{}, 0, time.Second, []SearchBackend{b}, func(*U, SearchBackend, string, int) ([]jx.M, string) {
		calls++
		return nil, "empty"
	})
	if calls != 1 || statuses[b.Name] != "empty" {
		t.Fatalf("dedup changed completion accounting: calls=%d status=%v", calls, statuses)
	}
}

func TestAuthenticatedSearchCachesIsolateOwnersAtBothLayers(t *testing.T) {
	for _, platform := range []string{"Telegram", "VK", "telegram", "vk"} {
		a := searchBackendCacheKey(platform, "cats", 1, false, "a")
		b := searchBackendCacheKey(platform, "cats", 1, false, "b")
		if a == "" || b == "" || a == b || searchBackendCacheKey(platform, "cats", 1, false, "") != "" ||
			searchBackendCacheKey(platform, "cats", 1, true, "a") != "" {
			t.Fatalf("unsafe native cache scope for %s", platform)
		}
		innerA, innerB := postSearchCacheKey(platform, "cats", "a"), postSearchCacheKey(platform, "cats", "b")
		if innerA == "" || innerB == "" || innerA == innerB || postSearchCacheKey(platform, "cats", "") != "" {
			t.Fatalf("unsafe adapter cache scope for %s", platform)
		}
	}
	if searchBackendCacheKey("YouTube", "cats", 1, false, "a") != searchBackendCacheKey("YouTube", "cats", 1, false, "b") ||
		postSearchCacheKey("youtube", "cats", "a") != postSearchCacheKey("youtube", "cats", "b") {
		t.Fatal("anonymous public search needlessly lost shared cache")
	}
}

func TestOrdinarySearchIndependentRoutesAndConfiguredLimit(t *testing.T) {
	backends := ordinaryPostSearchBackends(func(key string) bool { return key != "search_vk" }, false)
	if len(backends) != 2 || backends[0].Name != "Telegram" || backends[1].Name != "YouTube" {
		t.Fatalf("disabled route included: %v", len(backends))
	}
	u := (&App{}).User(context.Background(), "", nil)
	queries := []string{"one", "two", "three", "four"}
	got, _, statuses, completed := u.searchEngineRunBackendsWithLimit(QueryPlan{RU: queries}, 0, 100*time.Millisecond, backends, len(queries),
		func(worker *U, b SearchBackend, q string, _ int) ([]jx.M, string) {
			if b.Name == "YouTube" {
				<-worker.Ctx.Done()
				return nil, "unavailable"
			}
			return []jx.M{{"text": q}}, "ok"
		})
	if len(got[PlatformTelegram]) != 4 || completed["Telegram"] != 4 || statuses["Telegram"] != "ok" || statuses["YouTube"] != "unavailable" {
		t.Fatalf("slow backend starved ordinary search: %v %v %v", got, statuses, completed)
	}
}

func TestOrdinarySearchBackendPanicDoesNotStopOtherRoutes(t *testing.T) {
	u := (&App{}).User(context.Background(), "", func(string) {})
	terms := func(QueryPlan) []string { return []string{"one"} }
	backends := []SearchBackend{{Name: "broken", Platform: "broken", Terms: terms}, {Name: "working", Platform: "working", Terms: terms}}
	got, _, statuses, _ := u.searchEngineRunBackendsWithLimit(QueryPlan{}, 0, time.Second, backends, 1, func(_ *U, b SearchBackend, _ string, _ int) ([]jx.M, string) {
		if b.Name == "broken" {
			panic("test parser failure")
		}
		return []jx.M{{"text": "found"}}, "ok"
	})
	if len(got["working"]) != 1 || statuses["working"] != "ok" || statuses["broken"] != "unavailable" {
		t.Fatalf("backend failure was not isolated: %v %v", got, statuses)
	}
}
