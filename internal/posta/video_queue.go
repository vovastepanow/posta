package posta

import (
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strings"

	"posta/internal/jx"
)

// ---- Очередь роликов ----

type VideoJob struct {
	UID    string `json:"uid"`
	Key    string `json:"key"`
	Page   string `json:"page"`
	Via    string `json:"via"`
	Tries  int    `json:"tries"`
	NextAt int64  `json:"next_at"`
}

var tmePostRe = regexp.MustCompile(`^https://t\.me/`)

func jobVia(j VideoJob) string {
	if j.Via == "ytdlp" || j.Via == "tgu" {
		return j.Via
	}
	if tmePostRe.MatchString(j.Page) {
		return "tgu"
	}
	return "ytdlp"
}

func (a *App) videoQueue(ctx context.Context) []VideoJob {
	return KV(a, ctx, ytdlpQueueKey, []VideoJob{})
}

func (a *App) videoQueueUpdate(ctx context.Context, fn func([]VideoJob) []VideoJob) []VideoJob {
	out, _ := KVUpdate(a, ctx, ytdlpQueueKey, 0, func(jobs []VideoJob, _ bool) *[]VideoJob {
		next := fn(jobs)
		return &next
	})
	return out
}

// VideoEnqueue — запись пула в очередь на ролик (одна задача на запись). front — первым (ролик ждут).
func (a *App) VideoEnqueue(ctx context.Context, uid, key, page, via string, front bool) bool {
	if key == "" || page == "" {
		return false
	}
	via = jobVia(VideoJob{Via: via, Page: page})
	saved := a.videoQueueUpdate(ctx, func(jobs []VideoJob) []VideoJob {
		for i, j := range jobs {
			if j.UID == uid && j.Key == key {
				if front {
					jobs = append(append([]VideoJob{j}, jobs[:i]...), jobs[i+1:]...)
				}
				return jobs
			}
		}
		nj := VideoJob{UID: uid, Key: key, Page: page, Via: via}
		if len(jobs) < ytdlpQueueMax {
			if front {
				jobs = append([]VideoJob{nj}, jobs...)
			} else {
				jobs = append(jobs, nj)
			}
		}
		return jobs
	})
	for _, j := range saved {
		if j.UID == uid && j.Key == key && j.Page == page {
			a.KickVideoWorker()
			return true
		}
	}
	return false
}

func videoIsPreviewKey(k string) bool { return strings.HasPrefix(k, "preview:") }

func hashKey(prefix, s string) string {
	h := sha256.Sum256([]byte(s))
	return prefix + hex.EncodeToString(h[:])[:16]
}

func VideoPreviewKey(u string) string      { return hashKey("preview:", u) }
func videoPreviewStateKey(page, uid string) string {
	if VideoPageVia(page) == "tgu" {
		if uid == "" {
			return ""
		}
		return hashKey("video_preview:account:", uid+"\x00"+page)
	}
	return hashKey("video_preview:", page)
}

// PoolItemsEnqueueVideos — записи пула с ещё не скачанным роликом — в очередь (обычные ролики YouTube — только по кнопке).
func (a *App) PoolItemsEnqueueVideos(ctx context.Context, items []jx.M, uid string) {
	for _, it := range items {
		via := jx.Str(it, "video_via")
		page := jx.Str(it, "video_page")
		if (via != "ytdlp" && via != "tgu") || jx.Str(it, "video") != "" || page == "" || YtdlpIsWatchURL(page) {
			continue
		}
		a.VideoEnqueue(ctx, uid, ContentItemKey(it), page, via, false)
	}
}

func sha1Short(s string, n int) string {
	h := sha1.Sum([]byte(s))
	return hex.EncodeToString(h[:])[:n]
}
