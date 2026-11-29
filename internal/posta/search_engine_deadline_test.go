package posta

import (
	"context"
	"errors"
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
