package posta

import (
	"testing"

	"posta/internal/jx"
)

func TestCompletePostAlbumRejectsMissingAndUnknownAttachments(t *testing.T) {
	photo := jx.M{"image": "one"}
	video := jx.M{"image": "cover", "video": "two"}
	for _, post := range []jx.M{
		{"audio": "audio.mp3", "text": "a caption"},
		{"image": "one", "attachment_inventory_incomplete": true},
		{"image": "one", "gallery": []jx.M{photo, {}}},
		{"image": "one", "images": []string{"one", "two", "three"}, "gallery": []jx.M{photo, video}},
		{"gallery": []jx.M{photo, video}, "expected_video_count": 2},
		{"gallery": []jx.M{photo, video}, "source_attachments": []jx.M{{"kind": "video", "video": "two"}, {"kind": "photo", "image": "one"}}},
		{"image": "one", "source_attachments": []jx.M{{"kind": "document"}}},
	} {
		if _, ok := completePostAlbum(post); ok {
			t.Fatalf("incomplete post accepted: %v", post)
		}
	}
	if !PostItemHasMedia(jx.M{"audio": "audio.mp3"}) {
		t.Fatal("audio mistaken for text")
	}
}

func TestCompletePostAlbumPreservesOrder(t *testing.T) {
	for _, post := range []jx.M{
		{"image": "one", "images": []string{"one", "two", "three"}},
		{"image": "one", "images": []string{"one", "two", "three"}, "gallery": []jx.M{{"image": "one"}, {"image": "two"}, {"image": "three"}}},
	} {
		gallery, ok := completePostAlbum(post)
		if !ok || len(gallery) != 3 || jx.Str(gallery[2], "image") != "three" {
			t.Fatalf("album not preserved: %v %v", gallery, ok)
		}
	}
	post := jx.M{"image": "one", "gallery": []jx.M{{"image": "one"}, {"image": "cover", "video": "two"}},
		"expected_video_count": 1, "source_attachments": []jx.M{{"kind": "photo", "image": "one"}, {"kind": "video", "video": "two"}}}
	if gallery, ok := completePostAlbum(post); !ok || len(gallery) != 2 {
		t.Fatalf("valid mixed album deferred: %v", post)
	}
}
