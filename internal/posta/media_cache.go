package posta

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"posta/internal/config"
	"posta/internal/jx"
)

// ---- Кэш медиа: имя файла — хэш исходного адреса ----

var mediaNameRe = regexp.MustCompile(`^[a-f0-9]{32}\.[a-z0-9]{2,5}$`)

func MediaCacheName(url, ext string) string {
	h := sha256.Sum256([]byte(url))
	return hex.EncodeToString(h[:])[:32] + "." + ext
}

func (a *App) MediaWrite(name string, data []byte) (string, error) {
	release, err := a.reserveMediaCapacity(name, int64(len(data)))
	if err != nil {
		return "", err
	}
	defer release()
	if err := os.MkdirAll(a.Cfg.MediaDir, 0o775); err != nil {
		return "", Bad("Не удалось создать каталог кэша медиа.")
	}
	tmp, err := os.CreateTemp(a.Cfg.MediaDir, ".tmp-")
	if err != nil {
		return "", Bad("Не удалось сохранить файл в кэш медиа.")
	}
	_, werr := tmp.Write(data)
	tmp.Close()
	if werr != nil || os.Chmod(tmp.Name(), 0o644) != nil || os.Rename(tmp.Name(), filepath.Join(a.Cfg.MediaDir, name)) != nil {
		os.Remove(tmp.Name())
		return "", Bad("Не удалось сохранить файл в кэш медиа.")
	}
	return a.Cfg.MediaURL + "/" + name, nil
}

var imageExt = map[string]string{"jpeg": "jpg", "png": "png", "gif": "gif", "webp": "webp", "bmp": "bmp"}

// MediaStoreImage — картинка в кэш; адрес для браузера или "".
func (a *App) MediaStoreImage(url string, data []byte) string {
	_, format, err := image.DecodeConfig(bytes.NewReader(data))
	ext, ok := imageExt[format]
	if err != nil || !ok {
		return ""
	}
	if isJoyreactorImageURL(url) {
		if cropped := cropJoyreactorBadge(data, format); len(cropped) > 0 {
			data = cropped
		}
	}
	p, err := a.MediaWrite(MediaCacheName(url, ext), data)
	if err != nil {
		return ""
	}
	return p
}

// The footer is recognised by both its full-width orange strip and the shape of
// its logo. Anything ambiguous is left intact, including yellow meme captions.
var joyLogoMask = []string{
	"..##.................................................##....................................",
	"..##.................................................##....................................",
	"...#.................................................###...................................",
	".####...####..###...########..#####...#####....##########...####...#####.......####...#####",
	"..###..######.###..##..#####.######...#####...######.####..######..#####......######.#####.",
	"..###.###..##..##..##..###..########....####.###.....###..###..###.###.......###.....##....",
	"..###.##...###.######..##...########..######.###.....##...##...###.###.......##.....###....",
	"..###.##...###..####...##...###......#######.###.....##...##...###.###.......##.....###....",
	"..###.###..##...####...##....##.....####.###.###.....###..###..###.###....#..###.....##....",
	"..###..######...####...##....######.########..######.####..######..###...###..######.#####.",
	"..###...####.....###...##.....#####...######...####...###...####...###...##....####...#####",
	"..###............##........................................................................",
	".###............###........................................................................",
	"###.............##.........................................................................",
}

func isJoyreactorImageURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	return host == "joyreactor.cc" || strings.HasSuffix(host, ".joyreactor.cc") || host == "reactor.cc" || strings.HasSuffix(host, ".reactor.cc")
}

func cropJoyreactorBadge(data []byte, format string) []byte {
	if format != "png" && format != "jpeg" {
		return nil
	}
	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if w < 200 || h < 100 {
		return nil
	}
	orange := func(x, y int) bool {
		r, g, bl, _ := src.At(b.Min.X+x, b.Min.Y+y).RGBA()
		return r>>8 >= 235 && g>>8 >= 175 && g>>8 <= 210 && bl>>8 >= 35 && bl>>8 <= 75
	}
	// The left three quarters of every footer row must be almost solid orange.
	start := h
	for y := h - 1; y >= 0 && h-y <= min(64, h/20); y-- {
		n := 0
		for x := 0; x < w*3/4; x++ {
			if orange(x, y) {
				n++
			}
		}
		if n*100 < (w*3/4)*98 {
			break
		}
		start = y
	}
	if h-start < 5 || start == 0 || h-start >= min(64, h/20) {
		return nil
	}
	minX, minY, maxX, maxY := w, h, -1, -1
	for y := start; y < h; y++ {
		for x := w * 3 / 4; x < w; x++ {
			r, g, bl, _ := src.At(b.Min.X+x, b.Min.Y+y).RGBA()
			if r>>8 < 125 && g>>8 < 125 && bl>>8 < 125 {
				minX = min(minX, x)
				maxX = max(maxX, x)
				minY = min(minY, y)
				maxY = max(maxY, y)
			}
		}
	}
	lw, lh := maxX-minX+1, maxY-minY+1
	if lw < 30 || lh < 5 || lw < lh*5 || lw > lh*10 || maxX < w*9/10 {
		return nil
	}
	mismatch := 0
	for y := 0; y < len(joyLogoMask); y++ {
		for x := 0; x < len(joyLogoMask[y]); x++ {
			sx := minX + x*lw/len(joyLogoMask[y])
			sy := minY + y*lh/len(joyLogoMask)
			r, g, bl, _ := src.At(b.Min.X+sx, b.Min.Y+sy).RGBA()
			dark := r>>8 < 125 && g>>8 < 125 && bl>>8 < 125
			if dark != (joyLogoMask[y][x] == '#') {
				mismatch++
			}
		}
	}
	if mismatch*100 > len(joyLogoMask)*len(joyLogoMask[0])*25 {
		return nil
	}
	cropped := src.(interface {
		SubImage(image.Rectangle) image.Image
	}).SubImage(image.Rect(b.Min.X, b.Min.Y, b.Max.X, b.Min.Y+start))
	var out bytes.Buffer
	if format == "png" {
		err = png.Encode(&out, cropped)
	} else {
		err = jpeg.Encode(&out, cropped, &jpeg.Options{Quality: 92})
	}
	if err != nil {
		return nil
	}
	return out.Bytes()
}

// MediaStoreVideo — видео в кэш: из файла или скачать. Перекодированное — всегда .mp4.
func (u *U) MediaStoreVideo(url, file string, forceMP4 bool, headers map[string]string) string {
	if strings.TrimSpace(url) == "" {
		return ""
	}
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(urlPath(url)), "."))
	if forceMP4 || (ext != "mp4" && ext != "webm") {
		ext = "mp4"
	}
	tmp := ""
	if file == "" || !fileExists(file) {
		tmp = u.DownloadVideoTemp(url, config.VideoMaxBytes, headers)
		if tmp == "" {
			return ""
		}
		defer os.Remove(tmp)
		file = tmp
	}
	// Preserve the actual container even when the source URL is a page.
	switch sniffMime(file) {
	case "video/webm":
		ext = "webm"
	case "video/mp4":
		ext = "mp4"
	}
	return u.mediaCopyVideo(MediaCacheName(url, ext), file)
}

// Stream large videos into a temporary file in the destination filesystem;
// a failed or interrupted copy never replaces the existing playable cache.
func (a *App) mediaCopyVideo(name, file string) string {
	in, err := os.Open(file)
	if err != nil {
		return ""
	}
	defer in.Close()
	st, err := in.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() <= 0 || st.Size() > config.TelegramUploadMaxBytes {
		return ""
	}
	release, err := a.reserveMediaCapacity(name, st.Size())
	if err != nil {
		return ""
	}
	defer release()
	if err := os.MkdirAll(a.Cfg.MediaDir, 0o775); err != nil {
		return ""
	}
	tmp, err := os.CreateTemp(a.Cfg.MediaDir, ".tmp-")
	if err != nil {
		return ""
	}
	defer os.Remove(tmp.Name())
	n, copyErr := io.Copy(tmp, io.LimitReader(in, config.TelegramUploadMaxBytes+1))
	closeErr := tmp.Close()
	if copyErr != nil || closeErr != nil || n != st.Size() || n > config.TelegramUploadMaxBytes {
		return ""
	}
	if os.Chmod(tmp.Name(), 0o644) != nil || os.Rename(tmp.Name(), filepath.Join(a.Cfg.MediaDir, name)) != nil {
		return ""
	}
	return a.Cfg.MediaURL + "/" + name
}

// CacheDownloadedVideo — скачанный ролик → браузерный вариант → кэш.
func (u *U) CacheDownloadedVideo(url, downloaded string) string {
	if strings.TrimSpace(url) == "" || !fileExists(downloaded) {
		return ""
	}
	playable := u.BrowserPlayableVideo(downloaded)
	local := u.MediaStoreVideo(url, playable, playable != downloaded, nil)
	if playable != downloaded {
		os.Remove(playable)
	}
	return local
}

// MediaPath — путь файла кэша по адресу для браузера или "".
func (a *App) MediaPath(url string) string {
	prefix := a.Cfg.MediaURL + "/"
	if !strings.HasPrefix(url, prefix) {
		return ""
	}
	name := url[len(prefix):]
	if !mediaNameRe.MatchString(name) {
		return ""
	}
	return filepath.Join(a.Cfg.MediaDir, name)
}

func (a *App) MediaExisting(url string) string {
	if p := a.MediaPath(url); p != "" && fileExists(p) {
		return url
	}
	return ""
}

func MediaItemURLs(item jx.M) []string {
	var out []string
	add := func(e jx.M) {
		for _, f := range []string{"image_local", "video_local"} {
			if s := jx.Str(e, f); s != "" {
				out = append(out, s)
			}
		}
	}
	add(item)
	for _, e := range jx.Maps(item, "gallery") {
		add(e)
	}
	return out
}

// MediaRemove — удалить файл, если он не показывается ни одному пользователю.
func (a *App) MediaRemove(ctx context.Context, url string) {
	a.removeUnreferencedMedia(ctx, url)
}

// Recheck the live database immediately before deleting a cached file.
// A failed read must never be treated as absence of references.
func (a *App) removeUnreferencedMedia(ctx context.Context, url string) bool {
	p := a.MediaPath(url)
	if p == "" || a.DB == nil {
		return false
	}
	if _, protected := mediaProtect.Load(filepath.Base(p)); protected {
		return false
	}
	var used bool
	err := a.DB.Pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pool_items WHERE strpos(data::text, $1) > 0) OR EXISTS (SELECT 1 FROM history_items WHERE strpos(data::text, $1) > 0) OR EXISTS (SELECT 1 FROM public_posts WHERE strpos(data::text, $1) > 0)
		OR EXISTS (SELECT 1 FROM source_autopilot_content_results r WHERE r.policy_version=$2 AND r.published_at >= $3 AND strpos(r.post::text,$1)>0 AND `+autopilotCurrentContentRevisionSQL+`)
		OR EXISTS (SELECT 1 FROM source_autopilot_direct_results r WHERE r.policy_version=$2
			AND r.published_at >= $4 AND r.assessed_at >= $4 AND strpos(r.post::text,$1)>0 AND `+autopilotCurrentDirectRevisionSQL+`)`,
		url, TopicProfileVersion, time.Now().Add(-time.Duration(config.ContentMaxAgeDays)*24*time.Hour).Unix(),
		time.Now().Add(-autopilotDirectMaxAge).Unix()).Scan(&used)
	if err != nil || used {
		return false
	}
	return os.Remove(p) == nil
}

// MediaCleanup — удалить файлы, на которые не ссылается ни одна запись; свежие щадит. Массовое удаление блокируется.
func (u *U) MediaCleanup(pool []jx.M, includeFresh, force bool) int {
	if pool == nil {
		u.Log("Кэш медиа: очистка отменена — не удалось прочитать записи из базы.")
		return 0
	}
	keep := map[string]bool{}
	for _, it := range pool {
		for _, url := range MediaItemURLs(it) {
			if p := u.MediaPath(url); p != "" {
				keep[filepath.Base(p)] = true
			}
		}
	}
	previews := u.VideoPreviewKeepNames()
	if previews == nil {
		u.Log("Кэш медиа: очистка отменена — не удалось прочитать список видео.")
		return 0
	}
	for name := range previews {
		keep[name] = true
	}
	entries, _ := os.ReadDir(u.Cfg.MediaDir)
	all := 0
	var remove []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		all++
		info, err := e.Info()
		if _, protected := mediaProtect.Load(e.Name()); protected {
			continue
		}
		if err != nil || keep[e.Name()] || (!includeFresh && time.Since(info.ModTime()) < config.MediaCacheGraceSeconds*time.Second) {
			continue
		}
		remove = append(remove, e.Name())
	}
	if !force && ((all > 20 && len(pool) == 0) || (all > 0 && float64(len(remove))/float64(all) > config.MediaCacheCleanupMaxShare)) {
		u.Log("Кэш медиа: очистка остановлена — удалилось бы %d из %d файлов. Проверьте базу; удалить принудительно: posta media-cleanup --force", len(remove), all)
		return 0
	}
	n := 0
	for _, name := range remove {
		if u.removeUnreferencedMedia(u.Ctx, u.Cfg.MediaURL+"/"+name) {
			n++
		}
	}
	return n
}

// MediaReleaseRemoved — файлы записей, которые были в before и пропали из after.
func (a *App) MediaReleaseRemoved(ctx context.Context, before, after []jx.M) {
	for _, url := range removedMediaURLs(before, after) {
		a.MediaRemove(ctx, url)
	}
}

// A main image may also appear in its gallery and in multiple old posts.
// One live database reference check per removed URL is sufficient.
func removedMediaURLs(before, after []jx.M) []string {
	if len(before) == 0 {
		return nil
	}
	kept := map[string]bool{}
	for _, it := range after {
		for _, url := range MediaItemURLs(it) {
			kept[url] = true
		}
	}
	var removed []string
	for _, it := range before {
		for _, url := range MediaItemURLs(it) {
			if !kept[url] {
				kept[url] = true
				removed = append(removed, url)
			}
		}
	}
	return removed
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.Mode().IsRegular()
}

func urlPath(raw string) string {
	if i := strings.IndexAny(raw, "?#"); i >= 0 {
		raw = raw[:i]
	}
	if i := strings.Index(raw, "://"); i >= 0 {
		raw = raw[i+3:]
		if j := strings.Index(raw, "/"); j >= 0 {
			return raw[j:]
		}
		return "/"
	}
	return raw
}

func fmtMB(n int64) string { return fmt.Sprintf("%.1f", float64(n)/(1<<20)) }
