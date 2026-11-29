package posta

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"posta/internal/jx"
)

func TestAutopilotControlPanelSummary(t *testing.T) {
	checkpoint := jx.M{autopilotControlPanelKey: jx.M{"last_attempt_at": 1000, "results": jx.M{
		"Buffer":            jx.M{"status": "readable", "fresh": 12, "preliminary_completed": true, "preliminary_score": 30, "preliminary_pass": false, "post_probe": jx.M{"status": "completed_or_partial", "submitted": 6, "completed": 5, "eligible": 2, "secret": "not public"}},
		"Hootsuite":         jx.M{"status": "not_readable", "http_status": 429},
		"unknown publisher": jx.M{"status": "readable", "post_probe": jx.M{"eligible": 100}},
	}}}
	out := autopilotControlPanelSummary(checkpoint)
	if jx.Int(out, "panel_size") != 8 || jx.Int(out, "attempted") != 2 || jx.Int(out, "readable") != 1 ||
		jx.Int(out, "preliminary_completed") != 1 || jx.Int(out, "preliminary_pass") != 0 ||
		jx.Int(out, "submitted") != 6 || jx.Int(out, "completed") != 5 || jx.Int(out, "eligible") != 2 ||
		jx.Int(out, "sources_with_eligible") != 1 || jx.Bool(out, "independent_quality_measured") {
		t.Fatalf("invalid summary: %+v", out)
	}
	if raw := string(jx.Marshal(out)); strings.Contains(raw, "secret") || strings.Contains(raw, "unknown publisher") {
		t.Fatalf("untrusted checkpoint data escaped: %s", raw)
	}
}

func TestAutopilotControlRetryIsBounded(t *testing.T) {
	at := time.Unix(100000, 0)
	results := jx.M{}
	for i, f := range autopilotSMMControlFeeds {
		if got := autopilotControlNextPublisher(results, at); got != i {
			t.Fatalf("first pass order: got %d want %d", got, i)
		}
		results[f.name] = jx.M{"status": "readable", "at": at.Add(-2 * time.Hour).Unix(), "attempts": 1, "fresh": 10, "preliminary_completed": true, "preliminary_pass": false, "post_probe": jx.M{"submitted": 6, "completed": 6, "eligible": 0}}
	}
	if got := autopilotControlNextPublisher(results, at); got != -1 {
		t.Fatalf("completed negative verdict retried: %d", got)
	}
	results[autopilotSMMControlFeeds[0].name] = jx.M{"status": "not_readable", "at": at.Add(-2 * time.Hour).Unix(), "attempts": 1}
	if got := autopilotControlNextPublisher(results, at); got != 0 {
		t.Fatalf("unavailable publisher was not retried: %d", got)
	}
	jx.Map(results, autopilotSMMControlFeeds[0].name)["attempts"] = 2
	jx.Map(jx.Map(results, autopilotSMMControlFeeds[1].name), "post_probe")["completed"] = 5
	if got := autopilotControlNextPublisher(results, at); got != 1 {
		t.Fatalf("incomplete model batch was not retried: %d", got)
	}
	jx.Map(results, autopilotSMMControlFeeds[1].name)["at"] = at.Unix()
	if got := autopilotControlNextPublisher(results, at); got != -1 {
		t.Fatalf("retry backoff ignored: %d", got)
	}
}

func TestAutopilotControlCannotPreemptPrimaryWork(t *testing.T) {
	failure := errors.New("primary failed")
	for _, tc := range []struct {
		name      string
		warm      bool
		primary   error
		wantOrder string
	}{
		{"normal", false, nil, "primary control"},
		{"warm", true, nil, "primary"},
		{"failed", false, failure, "primary"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls []string
			err := autopilotRunPrimaryBeforeControl(context.Background(), tc.warm,
				func(context.Context) error { calls = append(calls, "primary"); return tc.primary },
				func(context.Context) error { calls = append(calls, "control"); return nil })
			if !errors.Is(err, tc.primary) || strings.Join(calls, " ") != tc.wantOrder {
				t.Fatalf("calls=%v err=%v", calls, err)
			}
		})
	}
}
