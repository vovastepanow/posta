package posta

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"posta/internal/imgx"
	"posta/internal/jx"
)

// ---- Миниатюры карточек календаря ----

const (
	thumbSide     = 160
	thumbKeepDays = 90
)

func (a *App) ThumbDir() string { return filepath.Join(a.Cfg.DataDir, "thumbs") }

func (a *App) ThumbFile(id string) string { return filepath.Join(a.ThumbDir(), id+".jpg") }

// PostThumbMake — миниатюра из первого файла поста (картинка — уменьшенная копия, видео — кадр); id или "".
func (a *App) PostThumbMake(media []jx.M) string {
	if len(media) == 0 {
		return ""
	}
	f := media[0]
	if kind := jx.Str(f, "kind"); kind == "audio" || kind == "document" || kind=="voice" {
		return ""
	}
	src := jx.Str(f, "path")
 cover:=jx.Str(f,"cover_path");if cover!=""&&fileExists(cover){src=cover}
	if src == "" || !fileExists(src) {
		return ""
	}
	os.MkdirAll(a.ThumbDir(), 0o775)
	id := randHex(6)
	out := a.ThumbFile(id)
	vf := fmt.Sprintf("scale=%d:%d:force_original_aspect_ratio=decrease", thumbSide, thumbSide)
	if src!=cover&&(jx.Str(f, "kind") == "video" || jx.Str(f,"kind")=="video_note") {
		if a.FFmpegRun([]string{"-ss", "1", "-i", src, "-frames:v", "1", "-vf", vf, "-q:v", "4", "-f", "image2"}, out, time.Minute) ||
			a.FFmpegRun([]string{"-i", src, "-frames:v", "1", "-vf", vf, "-q:v", "4", "-f", "image2"}, out, time.Minute) {
			return id
		}
		return ""
	}
	b, err := os.ReadFile(src)
	if err != nil {
		return ""
	}
	j := imgx.Shrink(b, thumbSide, 80, true)
	if len(j) == 0 || os.WriteFile(out, j, 0o644) != nil {
		return ""
	}
	return id
}

// ThumbOwned — миниатюра в очереди или журнале этого пользователя.
func (u *U) ThumbOwned(id string) bool {
	if !postIDRe.MatchString(id) {
		return false
	}
	var ok bool
	u.DB.Pool.QueryRow(u.Ctx, `SELECT EXISTS (SELECT 1 FROM outbox WHERE user_id = $1 AND data->>'thumb_id' = $2) OR EXISTS (SELECT 1 FROM published WHERE user_id = $1 AND data->>'thumb_id' = $2)`,
		u.ID, id).Scan(&ok)
	return ok
}

// ThumbGC — миниатюры старше 90 дней, на которые никто не ссылается.
func (a *App) ThumbGC(ctx context.Context) int {
	entries, _ := os.ReadDir(a.ThumbDir())
	n := 0
	for _, e := range entries {
		info, err := e.Info()
		if err != nil || time.Since(info.ModTime()) < thumbKeepDays*24*time.Hour {
			continue
		}
		id := strings.TrimSuffix(e.Name(), ".jpg")
		var used bool
		if err := a.DB.Pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM outbox WHERE data->>'thumb_id' = $1) OR EXISTS (SELECT 1 FROM published WHERE data->>'thumb_id' = $1)`, id).Scan(&used); err != nil {
			continue // failed lookup is not evidence that the file is unreferenced
		}
		if !used && os.Remove(filepath.Join(a.ThumbDir(), e.Name())) == nil {
			n++
		}
	}
	return n
}
