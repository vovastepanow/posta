package llm

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestFreeOnlyContextSkipsConfiguredPaidFallbackBeforeGate(t *testing.T) {
	var calls, gates atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(429)
		fmt.Fprint(w, `{"error":{"message":"free-models-per-day"}}`)
	}))
	defer server.Close()
	router := NewRouter(NewOllama("http://127.0.0.1:1"), NewOpenRouter(server.URL, "test", "", ""))
	router.LoadSettings = func() Settings {
		s := Preset("free")
		s.Roles[RoleClassify] = RoleConfig{Primary: Target{Provider: "openrouter", Model: "primary:free"}, Fallback: Target{Provider: "openrouter", Model: "paid"}}
		return s
	}
	ctx := WithCallGate(WithFreeOnly(context.Background()), func(_ context.Context, target Target) error {
		gates.Add(1)
		if !target.Free() {
			t.Error("paid fallback reached the budget gate")
		}
		return nil
	})
	req := &Request{Role: RoleClassify, Prompt: "test", Quiet: true}
	if _, err := router.Generate(ctx, req); err == nil {
		t.Fatal("provider outage became a successful verdict")
	}
	if calls.Load() != 1 || gates.Load() != 1 {
		t.Fatalf("unexpected calls=%d gates=%d", calls.Load(), gates.Load())
	}
	if req.FreeOnly {
		t.Fatal("mutated caller-owned request")
	}
}

func TestFreeAnswerDoesNotFetchPricesOrPoisonFreeBudget(t *testing.T) {
	var calls, gates atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/chat/completions" {
			t.Errorf("free answer fetched prices: %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[{"message":{"content":"ok"}}],"usage":{"prompt_tokens":10,"completion_tokens":2,"cost":0}}`)
	}))
	defer server.Close()
	router := NewRouter(NewOllama("http://127.0.0.1:1"), NewOpenRouter(server.URL, "test", "", ""))
	router.LoadSettings = func() Settings {
		s := Preset("free")
		s.Roles[RoleClassify] = RoleConfig{Primary: Target{Provider: "openrouter", Model: "primary:free"}, Fallback: Off}
		return s
	}
	ctx := WithCallGate(WithFreeOnly(context.Background()), func(_ context.Context, target Target) error {
		gates.Add(1)
		if !target.Free() {
			t.Errorf("free response poisoned paid budget with %s", target)
		}
		return nil
	})
	resp, err := router.Generate(ctx, &Request{Role: RoleClassify, Prompt: "test", Quiet: true})
	if err != nil || resp == nil || resp.Text != "ok" || resp.CostUSD != 0 || calls.Load() != 1 || gates.Load() != 1 {
		t.Fatalf("free result: %+v err=%v calls=%d gates=%d", resp, err, calls.Load(), gates.Load())
	}
}
