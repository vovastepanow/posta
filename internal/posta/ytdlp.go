package posta

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"posta/internal/jx"
	proxycore "posta/internal/proxy"
)

// yt-dlp (tools/bin/yt-dlp — самодостаточная сборка, Python в системе не нужен): списки и скачивание роликов TikTok, YouTube и X.
// JS-движок для YouTube — deno (tools/bin/deno). Очередь роликов — горутина сервера.

const (
	ytdlpListTimeout      = 30 * time.Second
	ytdlpDownloadTimeout  = 180 * time.Second
	ytdlpConvertTimeout   = 150 * time.Second
	ytdlpWatchMaxHeight   = 720
	ytdlpShortsMaxHeight  = 854
	ytdlpWatchMaxSeconds  = 600
	ytdlpWatchClipSeconds = 60 // длинный ролик YouTube: берётся только начало
	ytdlpQueueKey         = "ytdlp_queue"
	ytdlpQueueMax         = 500
	ytdlpTries            = 3
)

var ytdlpURLRe = regexp.MustCompile(`(?i)^https://[a-z0-9.-]+/[\x21-\x7e]*$`)

// YtdlpCheckURL — только https без пробелов и управляющих символов.
func YtdlpCheckURL(u string) (string, error) {
	if !ytdlpURLRe.MatchString(u) {
		return "", Bad("Некорректная ссылка для загрузки видео.")
	}
	return u, nil
}

func (a *App) ytdlpCacheDir() string {
	d := filepath.Join(a.Cfg.DataDir, "ytdlp-cache")
	os.MkdirAll(d, 0o775)
	return d
}

var progLineRe = regexp.MustCompile(`^PROG (\d+) (\S+) (\S+) (\S+)`)

// Limit all yt-dlp invocations, including playlist probes outside the video queue.
var ytdlpSlots = make(chan struct{}, 2)

// YtdlpRun — yt-dlp с общими аргументами проекта; адрес — после «--» у вызывающего.
func (a *App) YtdlpRun(ctx context.Context, args []string, timeout time.Duration, js bool, onProgress func(done, total int64, format string)) ExecResult {
	// A yt-dlp process can make multiple opaque network requests, so charging a
	// single call before starting it would bypass the per-request budget. Keep
	// leased autopilot jobs closed until requests can be metered individually.
	if job, leased := ctx.Value(autopilotLeaseContextKey{}).(*autopilotJob); leased && job != nil {
		return ExecResult{Code: -1, Stderr: "autopilot yt-dlp network budget unavailable"}
	}
	select {
	case ytdlpSlots <- struct{}{}:
		defer func() { <-ytdlpSlots }()
	case <-ctx.Done():
		return ExecResult{Code: -1, Stderr: ctx.Err().Error()}
	}
	cache := a.ytdlpCacheDir()
	base := []string{"--ignore-config", "--no-warnings"}
	// A loopback gateway routes each child request by its actual destination.
	// The external program never receives the upstream URL or password.
	for i,arg:=range args {
		if arg=="--" && i+1<len(args) {
			role:=proxycore.Media
			if contains(args,"--flat-playlist")||contains(args,"--skip-download")||contains(args,"--simulate")||((contains(args,"-j")||contains(args,"--dump-json"))&&!contains(args,"--no-simulate")){role=proxycore.Scraper}
			proxyURL,cleanup,err:=a.Proxies.ExternalProxy(ctx,args[i+1],false,role)
			if err!=nil{return ExecResult{Code:-1,Stderr:"Прокси загрузчика недоступен."}}
			defer cleanup()
			base=append(base,"--proxy",proxyURL)
			break
		}
	}
	if onProgress != nil {
		base = append(base, "--progress", "--newline", "--progress-template",
			"download:PROG %(progress.downloaded_bytes)s %(progress.total_bytes)s %(progress.total_bytes_estimate)s %(info.format_id)s")
	} else {
		base = append(base, "--no-progress")
	}
	if js {
		deno := filepath.Join(a.Cfg.Root, "tools/bin/deno")
		if fileExists(deno) {
			base = append(base, "--js-runtimes", "deno:"+deno)
		}
	} else {
		base = append(base, "--js-runtimes", "")
	}
	base = append(base, "--cache-dir", cache, "--socket-timeout", "15")
	var onLine func(string)
	if onProgress != nil {
		onLine = func(line string) {
			if m := progLineRe.FindStringSubmatch(line); m != nil {
				done, _ := strconv.ParseInt(m[1], 10, 64)
				total, _ := strconv.ParseInt(m[2], 10, 64)
				if total == 0 {
					total, _ = strconv.ParseInt(m[3], 10, 64)
				}
				onProgress(done, total, m[4])
			}
		}
	}
	env := append(os.Environ(), "PATH=/usr/local/bin:/usr/bin:/bin")
	return Exec(ctx, a.Cfg.YtDlp, append(base, args...), timeout, env, onLine)
}

// YtdlpErrorText — последняя строка stderr.
func YtdlpErrorText(r ExecResult) string {
	src := r.Stderr
	if src == "" {
		src = r.Stdout
	}
	var lines []string
	for _, l := range strings.Split(src, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			lines = append(lines, l)
		}
	}
	if len(lines) == 0 {
		if r.Stderr != "" {
			return r.Stderr
		}
		return "неизвестная ошибка"
	}
	return trimRunes(lines[len(lines)-1], 200)
}

// YtdlpList — записи площадки без скачивания: одна строка JSON на запись.
func (a *App) YtdlpList(ctx context.Context, u string, count int) ([]jx.M, error) {
	u, err := YtdlpCheckURL(u)
	if err != nil {
		return nil, err
	}
	r := a.YtdlpRun(ctx, []string{"--flat-playlist", "--playlist-end", strconv.Itoa(max(1, count)), "-j", "--", u}, ytdlpListTimeout, true, nil)
	if !r.OK && strings.TrimSpace(r.Stdout) == "" {
		return nil, Bad("Не удалось получить список: %s", YtdlpErrorText(r))
	}
	var items []jx.M
	for _, line := range strings.Split(r.Stdout, "\n") {
		if m := jx.Unmarshal([]byte(strings.TrimSpace(line))); m != nil {
			items = append(items, m)
		}
	}
	return items, nil
}

// ErrVideoTooLong — ролик длиннее лимита: повторять бессмысленно.
var ErrVideoTooLong = errors.New("ролик слишком длинный")

var watchURLRe = regexp.MustCompile(`^https://www\.youtube\.com/watch\?v=[A-Za-z0-9_-]{11}$`)

func YtdlpIsWatchURL(u string) bool { return watchURLRe.MatchString(u) }

// YtdlpDownload — скачать ролик в destDir; путь к файлу. Сколько скачиваний идёт сразу, решает очередь (videoWorkers).
func (a *App) YtdlpDownload(ctx context.Context, u, format, destDir string, maxBytes int64, onProgress func(done, total int64, format string)) (string, error) {
	u, err := YtdlpCheckURL(u)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(destDir, 0o775); err != nil {
		return "", Bad("Не удалось создать папку для ролика.")
	}
	watch := YtdlpIsWatchURL(u)
	args := []string{"-f", format, "--merge-output-format", "mp4", "--max-filesize", strconv.FormatInt(max(1, maxBytes), 10), "--no-playlist"}
	if watch {
		args = append(args, "--match-filter", fmt.Sprintf("duration<=%d", ytdlpWatchMaxSeconds))
	}
	tail := []string{"--no-simulate", "--print", "after_move:filepath", "-o", destDir + "/%(id)s.%(ext)s", "--", u}
	youtube := strings.Contains(u, "youtube.com/")
	run := func(args []string) ExecResult {
		r := a.YtdlpRun(ctx, append(args, tail...), ytdlpDownloadTimeout, !youtube, onProgress)
		if youtube && !r.OK {
			r = a.YtdlpRun(ctx, append(args, tail...), ytdlpDownloadTimeout, true, onProgress)
		}
		return r
	}
	r := run(args)
	file := ytdlpOutputPath(r.Stdout)
	if watch && r.OK && file == "" {
		// Длинный ролик целиком не берём, но превью играет: первая минута
		clip := []string{"-f", format, "--merge-output-format", "mp4", "--max-filesize", strconv.FormatInt(max(1, maxBytes), 10), "--no-playlist",
			"--download-sections", fmt.Sprintf("*0-%d", ytdlpWatchClipSeconds), "--force-keyframes-at-cuts"}
		r = run(clip)
		file = ytdlpOutputPath(r.Stdout)
	}
	if watch && r.OK && file == "" {
		return "", fmt.Errorf("%w: Ролик длиннее %d минут — откройте его на YouTube", ErrVideoTooLong, ytdlpWatchMaxSeconds/60)
	}
	absDest, _ := filepath.Abs(destDir)
	absFile, _ := filepath.Abs(file)
	if !r.OK || !fileExists(file) || !strings.HasPrefix(absFile, absDest+"/") {
		return "", Bad("Не удалось скачать ролик: %s", YtdlpErrorText(r))
	}
	return file, nil
}

func ytdlpOutputPath(stdout string) string {
	file := ""
	for _, line := range strings.Split(stdout, "\n") {
		if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "PROG ") {
			file = line
		}
	}
	return file
}

func (a *App) YtdlpCodec(file string) string {
	r := Exec(context.Background(), a.Cfg.FFprobe, []string{"-v", "error", "-select_streams", "v:0", "-show_entries", "stream=codec_name", "-of", "csv=p=0", file}, 20*time.Second, nil, nil)
	if !r.OK {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(r.Stdout))
}

// YtdlpH264 — не H.264 — перекодировать и заменить исходный файл.
func (a *App) YtdlpH264(file string) (string, error) {
	return a.ytdlpH264WithCodec(file, a.YtdlpCodec(file))
}

func (a *App) ytdlpH264WithCodec(file, codec string) (string, error) {
	if codec == "h264" {
		return file, nil
	}
	out := file + ".h264.mp4"
	ctx := a.ctxOrBg()
	if !acquireFFmpeg(ctx) {
		return "", ctx.Err()
	}
	defer releaseFFmpeg()
	r := Exec(ctx, a.Cfg.FFmpeg, []string{"-v", "error", "-y", "-i", file, "-c:v", "libx264", "-preset", "veryfast", "-crf", "23",
		"-c:a", "aac", "-movflags", "+faststart", "-f", "mp4", out}, ytdlpConvertTimeout, nil, nil)
	if !r.OK || !fileExists(out) {
		os.Remove(out)
		return "", Bad("Не удалось перекодировать ролик в H.264: %s", YtdlpErrorText(r))
	}
	if err := os.Rename(out, file); err != nil {
		os.Remove(out)
		return "", Bad("Не удалось заменить ролик перекодированным.")
	}
	return file, nil
}

// YtdlpFormatFor — формат по площадке: шортсы — H.264 до 480p, обычный ролик — до 720p, TikTok — H.264 или MP4.
func YtdlpFormatFor(page string) string {
	if rutubeVideoRe.MatchString(page) {
		// Rutube advertises mirrored HLS formats. Prefer the first CDN and a
		// modest resolution; the fallback keeps older/single-CDN responses usable.
		return "b[height<=480][format_id$=-0]/b[height<=480]/b"
	}
	if YtdlpIsWatchURL(page) {
		h := ytdlpWatchMaxHeight
		return fmt.Sprintf("bv*[vcodec^=avc1][height<=%d]+ba[ext=m4a]/b[ext=mp4][height<=%d]/b[ext=mp4]", h, h)
	}
	if strings.Contains(page, "youtube.com/") {
		return fmt.Sprintf("bv*[vcodec^=avc1][height<=%d]+ba[ext=m4a]/b[ext=mp4]", ytdlpShortsMaxHeight)
	}
	return "b[vcodec^=h264]/b[vcodec^=avc1]/b[ext=mp4]/b"
}

// Prefer a compact stream with audio for the first, editorial assessment.
// If no <=360p stream exists, use the smallest available complete stream.
func YtdlpAnalysisFormat() string {
	return "bv*[height<=360]+ba/b[height<=360]/w"
}

func ytdlpAlternatePlaybackFormat(page string) string {
	if rutubeVideoRe.MatchString(page) {
		return "b[height<=480][format_id$=-1]/b[height<=480]/b"
	}
	return ""
}
