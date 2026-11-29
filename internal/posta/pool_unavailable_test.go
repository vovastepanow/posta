package posta

import (
	"testing"

	"posta/internal/jx"
)

func TestUnavailablePoolVideo(t *testing.T) {
	tests := []struct {
		item jx.M
		want bool
	}{
		{jx.M{"video_via": "ytdlp", "video_unavailable": true}, true},
		{jx.M{"video_via": "ytdlp", "video_unavailable": false}, false},
		{jx.M{"video_via": "tgu", "video_unavailable": true}, false},
		{jx.M{"image": "photo"}, false},
	}
	for _, tc := range tests {
		if got := poolUnavailableVideo(tc.item); got != tc.want {
			t.Errorf("item %v: got %v, want %v", tc.item, got, tc.want)
		}
	}
}

func TestPoolMaintenanceKeepsRetryableVideosAndBoundary(t *testing.T) {
	const cutoff = 100
	for _, tc := range []struct {
		item jx.M
		want bool
	}{
		{jx.M{"pooled_at": 100}, false},
		{jx.M{"pooled_at": 99}, true},
		{jx.M{"timestamp": 101}, false},
		{jx.M{}, true},
		{jx.M{"pooled_at": 101, "video_via": "tgu", "video_unavailable": true}, false},
		{jx.M{"pooled_at": 101, "video_via": "ytdlp", "video_unavailable": true}, true},
	} {
		if got := poolNeedsMaintenance(tc.item, cutoff); got != tc.want {
			t.Errorf("item %v: got %v, want %v", tc.item, got, tc.want)
		}
	}
}
