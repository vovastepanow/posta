package posta

import (
	"encoding/json"
	"math"
	"testing"
)

func TestCompleteWhisperTranscriptRejectsMissingOrUncertainAudio(t *testing.T) {
	segment := func(from, to int, text string, p float64) map[string]any {
		return map[string]any{"offsets": map[string]any{"from": from, "to": to}, "text": text, "tokens": []any{map[string]any{"id": 123, "p": p}}}
	}
	tests := []struct {
		name     string
		segments []map[string]any
		want     bool
	}{
		{"complete", []map[string]any{segment(0, 5000, "полная", .9), segment(5000, 10000, "расшифровка", .9)}, true},
		{"missing end", []map[string]any{segment(0, 5000, "обрыв", .9)}, false},
		{"missing beginning", []map[string]any{segment(4000, 10000, "обрыв", .9)}, false},
		{"low confidence", []map[string]any{segment(0, 10000, "неразборчиво", .1)}, false},
		{"empty", nil, false},
		{"empty timed segment", []map[string]any{segment(0, 5000, "valid", .99), segment(5000, 10000, "", .99)}, false},
		{"missing token confidence", []map[string]any{segment(0, 5000, "valid", .99), {"offsets": map[string]any{"from": 5000, "to": 10000}, "text": "unsupported"}}, false},
		{"weak last segment", []map[string]any{segment(0, 3000, "good", .99), segment(3000, 6000, "good", .99), segment(6000, 10000, "weak", .4)}, false},
		{"nonmonotonic end", []map[string]any{segment(0, 6000, "good", .99), segment(5500, 5800, "overlap", .99), segment(6000, 10000, "good", .99)}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			raw, _ := json.Marshal(map[string]any{"transcription": tc.segments})
			out, err := completeWhisperTranscript(raw, 10)
			if (err == nil) != tc.want {
				t.Fatalf("text=%q err=%v", out, err)
			}
		})
	}
}

func TestPublicAudioDurationBound(t *testing.T) {
	for _, duration := range []float64{-1, 0, 120.01, math.NaN(), math.Inf(1)} {
		if validPublicAudioDuration(duration) {
			t.Fatalf("invalid duration accepted: %v", duration)
		}
	}
	for _, duration := range []float64{.1, 1, 120} {
		if !validPublicAudioDuration(duration) {
			t.Fatalf("valid duration rejected: %v", duration)
		}
	}
}
