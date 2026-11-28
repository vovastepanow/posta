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
