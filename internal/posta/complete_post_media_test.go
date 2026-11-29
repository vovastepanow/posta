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
		{"audio_declared": true, "text": "a caption"},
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

func TestCompletePostAlbumSingleGalleryMustMatchPrimaryMedia(t *testing.T) {
	photo := jx.M{"image": "one"}
	video := jx.M{"image": "cover", "video": "two"}
	for _, post := range []jx.M{
		{"text": "caption", "gallery": []jx.M{photo}},
		{"image": "other", "gallery": []jx.M{photo}},
		{"image": "other", "images": []string{"other", "third"}, "gallery": []jx.M{photo}},
		{"text": "caption", "gallery": []jx.M{video}},
		{"image": "cover", "video": "different", "gallery": []jx.M{video}},
		{"image": "other", "video": "two", "gallery": []jx.M{video}},
		{"image": "one", "video": "two", "gallery": []jx.M{photo}},
	} {
		if _, ok := completePostAlbum(post); ok {
			t.Fatalf("single gallery member lost during assessment: %v", post)
		}
	}
	for _, post := range []jx.M{
		{"image": "one", "gallery": []jx.M{photo}},
		{"images": []string{"one"}, "gallery": []jx.M{photo}},
		{"image": "cover", "video": "two", "gallery": []jx.M{video}},
	} {
		if album, ok := completePostAlbum(post); !ok || len(album) != 0 {
			t.Fatalf("consistent single attachment rejected: %v", post)
		}
	}
}

func TestUnresolvedAttachmentIsStillMedia(t *testing.T) {
	for _, p := range []jx.M{
		{"media_incomplete":true, "text":"caption"},
		{"video_unavailable":true, "text":"caption"},
		{"audio_declared":true, "text":"caption"},
		{"source_attachments":[]any{"malformed"}, "text":"caption"},
	} {
		if !PostItemHasMedia(p) || postMediaInventoryComplete(p) {
			t.Fatalf("unresolved attachment treated as text-only: %v",p)
		}
	}
}

func TestCompletePostAlbumSingleInventoryMatchesPrimaryMedia(t *testing.T) {
	photo := jx.M{"kind": "photo", "image": "one"}
	video := jx.M{"kind": "video", "video": "two"}
	page := jx.M{"kind": "video", "video_page": "https://vk.com/video-1_2", "video_via": "ytdlp"}
	for _, post := range []jx.M{
		{"image": "different", "source_attachments": []jx.M{photo}},
		{"image": "one", "video": "two", "source_attachments": []jx.M{photo}},
		{"image": "one", "source_attachments": []jx.M{{"kind": "photo"}}},
		{"video": "different", "source_attachments": []jx.M{video}},
		{"video": "two", "source_attachments": []jx.M{{"kind": "video"}}},
		{"video_page": "https://vk.com/video-1_3", "video_via": "ytdlp", "source_attachments": []jx.M{page}},
		{"video_page": "https://vk.com/video-1_2", "video_via": "ytdlp", "video": "other", "source_attachments": []jx.M{page}},
	} {
		if postMediaInventoryComplete(post) {
			t.Fatalf("mismatched singleton accepted: %v", post)
		}
	}
	for _, post := range []jx.M{
		{"image": "one", "source_attachments": []jx.M{photo}},
		{"video": "two", "source_attachments": []jx.M{video}},
		{"video_page": "https://vk.com/video-1_2", "video_via": "ytdlp", "source_attachments": []jx.M{page}},
	} {
		if !postMediaInventoryComplete(post) {
			t.Fatalf("valid singleton rejected: %v", post)
		}
	}
}
