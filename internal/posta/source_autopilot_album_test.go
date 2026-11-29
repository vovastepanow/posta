package posta

import (
	"testing"

	"posta/internal/jx"
)

func TestAutopilotAlbumReadinessRequiresEveryAssessedMember(t *testing.T) {
	post := jx.M{"image": "one", "image_local": "one-local", "gallery": []jx.M{
		{"image": "one", "image_local": "one-local"},
		{"image": "poster", "image_local": "poster-local", "video": "two", "video_local": "two-local"},
	}, "repeat_file_hashes": []string{"hash1", "hash2"}}
	analysis := jx.M{"media_evidence_complete": true, "album_members_assessed": 2}
	existing := func(s string) string { return s }
	if !autopilotSavedMediaReady(post, analysis, existing) {
		t.Fatal("complete mixed album not ready")
	}
	if autopilotSavedMediaReady(post, jx.M{"media_evidence_complete": true}, existing) {
		t.Fatal("unknown member count accepted")
	}
	if autopilotSavedMediaReady(post, analysis, func(s string) string {
		if s == "two-local" {
			return ""
		}
		return s
	}) {
		t.Fatal("missing second attachment accepted")
	}
	album, _ := completePostAlbum(post)
	local := autopilotLocalAlbumRecord(post, album)
	g := ContentGallery(local)
	if len(g) != 2 || jx.Str(g[0], "image") != "one-local" || jx.Str(g[1], "video") != "two-local" || jx.Str(g[1], "image") != "poster-local" {
		t.Fatalf("delivery used unassessed remote media: %v", local)
	}
}

func TestAutopilotAlbumInputChangesOnEdit(t *testing.T) {
	post := jx.M{"text": "old text", "image": "one", "images": []string{"one", "two"}}
	album, _ := completePostAlbum(post)
	key := autopilotAlbumInputKey(post, album)
	if key == autopilotAlbumInputKey(jx.Merge(post, jx.M{"text": "edited text"}), album) {
		t.Fatal("edited caption reused album assessment")
	}
	album[1]["image"] = "different"
	if key == autopilotAlbumInputKey(post, album) {
		t.Fatal("changed member reused album assessment")
	}
}

func TestAutopilotSingleDeliveryNormalizesRedundantMedia(t *testing.T) {
	photo := jx.M{"image": "remote-photo", "images": []string{"remote-photo"},
		"image_local": "cached-photo", "gallery": []jx.M{{"image": "remote-photo"}},
		"source_attachments": []jx.M{{"kind": "photo", "image": "remote-photo"}}}
	video := jx.M{"image": "remote-cover", "images": []string{"remote-cover"},
		"image_local": "cached-cover", "video": "remote-video", "video_local": "cached-video",
		"gallery": []jx.M{{"image": "remote-cover", "video": "remote-video"}}}
	analysis := jx.M{"media_evidence_complete": true}
	existing := func(s string) string { return s }
	for _, post := range []jx.M{photo, video} {
		isVideo := PostItemHasVideo(post)
		if !autopilotSavedMediaReady(post, analysis, existing) {
			t.Fatalf("invalid input fixture: %v", post)
		}
		rec := autopilotLocalSingleRecord(post, isVideo)
		if !autopilotSavedMediaReady(rec, analysis, existing) ||
			ContentImageKey(rec) != jx.Str(post, "image_local") ||
			len(jx.Strs(rec, "images")) != 1 ||
			jx.Strs(rec, "images")[0] != ContentImageKey(rec) {
			t.Fatalf("normalized media failed final readiness: %v", rec)
		}
		if isVideo && jx.Str(rec, "video") != "cached-video" {
			t.Fatal("delivery did not use cached video")
		}
		if jx.Str(post, "image") == jx.Str(rec, "image") {
			t.Fatal("original assessment input was mutated")
		}
	}
}
