package posta

import (
	"os"
	"path/filepath"
	"testing"

	"posta/internal/config"
	"posta/internal/jx"
)

func TestNewOutboxFilesCannotOverwriteAttachmentWithCover(t *testing.T) {
	a := &App{Cfg: config.Server{DataDir: t.TempDir()}}
	dir := t.TempDir()
	write := func(name, content string) string {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	video := write("clip.mp4", "video")
	photo := write("cover-1.jpg", "photo")
	cover := write("cover.jpg", "cover")
	original := []jx.M{{"path": photo}, {"path": video, "cover_path": cover}}
	id := randHex(6)
	media, err := a.outboxMediaMove("", id, original)
	if err != nil {
		t.Fatal(err)
	}
	for i, path := range []string{jx.Str(media[0], "path"), jx.Str(media[1], "path"), jx.Str(media[1], "cover_path")} {
		got, err := os.ReadFile(path)
		want := []string{"photo", "video", "cover"}[i]
		if err != nil || string(got) != want {
			t.Fatalf("stored file %d: %q, err=%v", i, got, err)
		}
	}
	if jx.Str(original[0], "path") != photo || jx.Str(original[1], "cover_path") != cover {
		t.Fatal("source metadata was mutated")
	}
}
