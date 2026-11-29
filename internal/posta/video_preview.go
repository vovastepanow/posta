package posta

import (
	"context"
	"encoding/json"
	"path/filepath"
	"regexp"
	"time"

	"posta/internal/config"
	"posta/internal/jx"
)

// ---- Ролик по кнопке и первые ролики превью ----

var videoPreviewLimits = map[string]int{"tgu": 2, "ytdlp": 12}

var (
	tmePostURLRe  = regexp.MustCompile(`^https://t\.me/[A-Za-z0-9_]{4,32}/\d+$`)
	tiktokVideoRe = regexp.MustCompile(`^https://www\.tiktok\.com/@([^/]+)/video/\d{5,25}$`)
	ytShortsURLRe = regexp.MustCompile(`^https://www\.youtube\.com/shorts/[A-Za-z0-9_-]{11}$`)
	rutubeVideoRe = regexp.MustCompile(`^https://(?:www\.)?rutube\.ru/video/[a-fA-F0-9]{32}/?$`)
	vkVideoRe     = regexp.MustCompile(`^https://(?:www\.)?(?:vk\.com|vkvideo\.ru)/video-?[0-9]+_[0-9]+$`)
)

// VideoPageVia — поддерживаемая публичная страница видео или "" для неизвестных адресов.
func VideoPageVia(u string) string {
	if dzenVideoStream(u) {
		return "ytdlp"
	}
	if tmePostURLRe.MatchString(u) {
		return "tgu"
	}
	if m := tiktokVideoRe.FindStringSubmatch(u); m != nil && IsValidTikTokUser(m[1]) {
		return "ytdlp"
	}
	if ytShortsURLRe.MatchString(u) || YtdlpIsWatchURL(u) || rutubeVideoRe.MatchString(u) || vkVideoRe.MatchString(u) {
		return "ytdlp"
	}
	return ""
}

// TelegramBigVideosViaAccount — большие видео Telegram без файла докачивает личный аккаунт (video_via = tgu).
func (u *U) TelegramBigVideosViaAccount(posts []jx.M) []jx.M {
	if !u.TelegramUserConnected() {
		return posts
	}
	for _, p := range posts {
		if jx.Bool(p, "video_unavailable") && len(jx.Maps(p, "source_attachments")) <= 1 && VideoPageVia(jx.Str(p, "url")) == "tgu" {
			p["video_unavailable"], p["video_via"], p["video_page"] = false, "tgu", jx.Str(p, "url")
		}
	}
	return posts
}

// VideoPreviewStatus — {status: none|queued|running|done|failed, local, error, at}.
func (a *App) VideoPreviewStatus(ctx context.Context, u, uid string) jx.M {
	st := jx.M{"status": "none", "local": "", "error": "", "at": 0}
	key := videoPreviewStateKey(u, uid)
	if key == "" {
		return st
	}
	var saved jx.M
	if a.KVGet(ctx, key, &saved) {
		for k := range st {
			if v, ok := saved[k]; ok {
				st[k] = v
			}
		}
	}
	if jx.Str(st, "status") == "done" {
		local := a.MediaExisting(jx.Str(st, "local"))
		if local == "" || (VideoPageVia(u) == "tgu" && !a.CachedMediaAllowed(ctx, uid, filepath.Base(local))) {
			return jx.M{"status": "none", "local": "", "error": "", "at": 0}
		}
	}
	return st
}

func (a *App) videoPreviewSave(ctx context.Context, u string, fields jx.M, uid string) {
	key := videoPreviewStateKey(u, uid)
	if key == "" {
		return
	}
	KVUpdate(a, ctx, key, 2*24*time.Hour, func(old jx.M, _ bool) *jx.M {
		if old == nil {
			old = jx.M{}
		}
		for k, v := range fields {
			old[k] = v
		}
		return &old
	})
}

func (a *App) videoPreviewJobsOf(ctx context.Context, uid, via string) int {
	n := 0
	for _, j := range a.videoQueue(ctx) {
		if j.UID == uid && videoIsPreviewKey(j.Key) && jobVia(j) == via {
			n++
		}
	}
	return n
}

func videoPreviewQueued(jobs []VideoJob, page, uid string) bool {
	key := VideoPreviewKey(page)
	for _, j := range jobs {
		if (uid == "" || j.UID == uid) && j.Key == key && j.Page == page {
			return true
		}
	}
	return false
}

func (a *App) videoPreviewJobExists(ctx context.Context, u, uid string) bool {
	return videoPreviewQueued(a.videoQueue(ctx), u, uid)
}

// VideoFetchEnqueue — ролик адреса в очередь: одна задача на адрес, лимит на пользователя. limited — лимит исчерпан.
func (a *App) VideoFetchEnqueue(ctx context.Context, u, via, uid string, front bool) (jx.M, bool) {
	st := a.VideoPreviewStatus(ctx, u, uid)
	if via == "tgu" && uid == "" {
		return st, true
	}
	status := jx.Str(st, "status")
	if status == "done" {
		return st, false
	}
	if (status == "queued" || status == "running") && a.videoPreviewJobExists(ctx, u, uid) {
		if front && status == "queued" {
			a.VideoEnqueue(ctx, uid, VideoPreviewKey(u), u, via, true)
		}
		return st, false
	}
	if a.videoPreviewJobsOf(ctx, uid, via) >= videoPreviewLimits[via] && !(front && a.videoPreviewEvictOne(ctx, uid, via)) {
		return st, true
	}
	a.videoPreviewSave(ctx, u, jx.M{"status": "queued", "local": "", "error": "", "at": now()}, uid)
	if !a.VideoEnqueue(ctx, uid, VideoPreviewKey(u), u, via, front) {
		if via != "tgu" && a.videoPreviewJobExists(ctx, u, "") {
			return a.VideoPreviewStatus(ctx, u, uid), false
		}
		// Do not advertise work that was rejected by a full or unavailable queue.
		a.videoPreviewSave(ctx, u, jx.M{"status": "none", "error": "Очередь загрузок недоступна или заполнена.", "at": now()}, uid)
		return a.VideoPreviewStatus(ctx, u, uid), true
	}
	return a.VideoPreviewStatus(ctx, u, uid), false
}

func (a *App) videoPreviewEvictOne(ctx context.Context, uid, via string) bool {
	var evicted *VideoJob
	a.videoQueueUpdate(ctx, func(jobs []VideoJob) []VideoJob {
		for i := len(jobs) - 1; i >= 0; i-- {
			j := jobs[i]
			if j.UID != uid || !videoIsPreviewKey(j.Key) || jobVia(j) != via || jx.Str(a.VideoPreviewStatus(ctx, j.Page, j.UID), "status") != "queued" {
				continue
			}
			evicted = &j
			return append(jobs[:i], jobs[i+1:]...)
		}
		return jobs
	})
	if evicted == nil {
		return false
	}
	a.videoPreviewSave(ctx, evicted.Page, jx.M{"status": "none", "local": "", "error": "", "at": now()}, evicted.UID)
	return true
}

// VideoPreviewKeepNames — файлы, скачанные по кнопке за сутки: очистка кэша их не трогает.
func (a *App) VideoPreviewKeepNames() map[string]bool {
	out := map[string]bool{}
	rows, err := a.DB.Pool.Query(a.ctxOrBg(), `SELECT value FROM kv WHERE key LIKE 'video_preview:%'`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	for rows.Next() {
		var raw []byte
		if rows.Scan(&raw) != nil {
			return nil
		}
		var st struct {
			Status string `json:"status"`
			Local  string `json:"local"`
			At     int64  `json:"at"`
		}
		if json.Unmarshal(raw, &st) != nil {
			return nil
		}
		if st.Status != "done" || now()-st.At >= config.DaySeconds {
			continue
		}
		if p := a.MediaPath(st.Local); p != "" {
			out[filepath.Base(p)] = true
		}
	}
	if rows.Err() != nil {
		return nil
	}
	return out
}
