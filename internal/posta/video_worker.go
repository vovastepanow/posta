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
	"sync"
	"time"

	"posta/internal/config"
	"posta/internal/jx"
	"posta/internal/tgclient"
)

// ---- Воркер очереди: горутина, будится при постановке задачи и по окончании ролика ----

var videoWake = make(chan struct{}, 1)

// Queue previews freely, but process only two yt-dlp videos at a time.
var videoWorkers = map[string]int{"ytdlp": 2, "tgu": 1}

// videoRunning — задачи, которые уже качаются (uid|key), и сколько их по способу.
var videoRunning = struct {
	sync.Mutex
	jobs map[string]bool
	via  map[string]int
}{jobs: map[string]bool{}, via: map[string]int{}}

func (a *App) KickVideoWorker() {
	select {
	case videoWake <- struct{}{}:
	default:
	}
}

// RunVideoWorker — обработка очереди роликов до остановки процесса: несколько роликов параллельно (videoWorkers).
func (a *App) RunVideoWorker(ctx context.Context) {
	t := time.NewTicker(20 * time.Second)
	defer t.Stop()
	var wg sync.WaitGroup
	for {
		for ctx.Err() == nil {
			job := a.nextVideoJob(ctx)
			if job == nil {
				break
			}
			wg.Add(1)
			go func(j VideoJob) {
				defer wg.Done()
				defer a.videoJobRelease(j)
				a.runVideoJob(ctx, j)
			}(*job)
		}
		select {
		case <-ctx.Done():
			wg.Wait()
			return
		case <-videoWake:
		case <-t.C:
		}
	}
}

// nextVideoJob — следующая задача, которая ещё не качается и для которой есть свободный слот; задача сразу помечается занятой.
func (a *App) nextVideoJob(ctx context.Context) *VideoJob {
	videoRunning.Lock()
	defer videoRunning.Unlock()
	j := selectVideoJob(a.videoQueue(ctx), now(), videoRunning.jobs, videoRunning.via)
	if j != nil {
		videoRunning.jobs[progressKey(j.UID, j.Key)] = true
		videoRunning.via[jobVia(*j)]++
	}
	return j
}

// Preserve preview priority and queue order on ties without sorting all due jobs.
func selectVideoJob(jobs []VideoJob, t int64, running map[string]bool, active map[string]int) *VideoJob {
	best := -1
	for i, j := range jobs {
		via := jobVia(j)
		if j.NextAt > t || running[progressKey(j.UID, j.Key)] || active[via] >= videoWorkers[via] {
			continue
		}
		if best < 0 {
			best = i
			continue
		}
		preview, bestPreview := videoIsPreviewKey(j.Key), videoIsPreviewKey(jobs[best].Key)
		if preview && !bestPreview || preview == bestPreview && j.NextAt < jobs[best].NextAt {
			best = i
		}
	}
	if best < 0 {
		return nil
	}
	j := jobs[best]
	return &j
}

// videoJobRelease — слот задачи свободен: воркер берёт следующую.
func (a *App) videoJobRelease(j VideoJob) {
	videoRunning.Lock()
	delete(videoRunning.jobs, progressKey(j.UID, j.Key))
	videoRunning.via[jobVia(j)]--
	videoRunning.Unlock()
	a.KickVideoWorker()
}

func (a *App) runVideoJob(ctx context.Context, j VideoJob) {
	if j.Key == "" {
		a.videoDropJob(ctx, j)
		return
	}
	u := a.User(ctx, j.UID, a.ParserLogger(j.UID))
	if videoIsPreviewKey(j.Key) {
		a.videoPreviewSave(ctx, j.Page, jx.M{"status": "running", "error": ""}, j.UID)
	}
	times := []string{}
	stage := func(name string, fn func() error) error {
		t0 := time.Now()
		err := fn()
		times = append(times, fmt.Sprintf("%s %.1f с", name, time.Since(t0).Seconds()))
		return err
	}
	tries := j.Tries + 1
	label := "записи пула "
	if videoIsPreviewKey(j.Key) {
		label = "превью "
	}
	label += trimRunes(j.Page, 80)
	var file, local string
	err := func() error {
		tgu := jobVia(j) == "tgu"
		if tgu {
			progressSave(j, "telegram", nil)
		} else {
			progressSave(j, "probe", nil)
		}
		// Своя папка у каждой задачи: один и тот же ролик могут качать сразу две задачи (превью и запись пула)
		dir := filepath.Join(a.ytdlpCacheDir(), "downloads", sha1Short(j.UID+"|"+j.Key, 16))
		defer os.RemoveAll(dir)
		if err := stage("скачивание", func() error {
			var err error
			if tgu {
				file, err = a.tguDownload(ctx, j, dir)
			} else {
				file, err = a.YtdlpDownload(ctx, j.Page, YtdlpFormatFor(j.Page), dir, config.TelegramUploadMaxBytes, progressTracker(j))
			}
			return err
		}); err != nil {
			return err
		}
		codec := a.YtdlpCodec(file)
		name := "подготовка"
		if codec != "h264" {
			pc := 98.0
			progressSave(j, "convert", &pc)
			name = "перекодирование"
		}
		if err := stage(name, func() error {
			h, err := a.ytdlpH264WithCodec(file, codec)
			if err != nil {
				return err
			}
			// Ролик yt-dlp уже H.264 до 720p с moov в начале — в кэш как есть: тяжёлое перекодирование только задержало бы показ
			if tgu {
				local = u.cachePrivateTelegramVideo(j.Page, h)
			} else if Mp4HasFastStart(h) {
				local = u.MediaStoreVideo(j.Page, h, true, nil)
			} else {
				local = u.CacheDownloadedVideo(j.Page, h)
			}
			return nil
		}); err != nil {
			return err
		}
		if local == "" {
			return errors.New("не удалось сохранить ролик в кэш")
		}
		return nil
	}()
	if err != nil {
		u.Log("-> Ролик %s — попытка %d не удалась: %s.", label, tries, strings.Join(times, ", "))
		var flood *tgclient.FloodError
		if jobVia(j) == "tgu" && errors.As(err, &flood) {
			next := now() + int64(max(1, flood.Seconds)) + 1
			a.videoQueueUpdate(ctx, func(jobs []VideoJob) []VideoJob {
				return deferTelegramJobs(jobs, j.UID, next)
			})
			if videoIsPreviewKey(j.Key) {
				a.videoPreviewSave(ctx, j.Page, jx.M{"status": "queued", "error": flood.Error(), "at": now()}, j.UID)
			}
			u.Log("-> Telegram: скачивание отложено до окончания ограничения (%d с).", flood.Seconds)
			return
		}
		a.videoJobFailed(ctx, u, j, err.Error(), errors.Is(err, ErrVideoTooLong))
		return
	}
	if err := a.videoAttach(ctx, j, local); err != nil {
		u.Log("-> Не удалось сохранить готовый ролик в записи: %v", err)
		a.videoQueueUpdate(ctx, func(jobs []VideoJob) []VideoJob {
			for i := range jobs {
				if jobs[i].UID == j.UID && jobs[i].Key == j.Key {
					jobs[i].NextAt = now() + 60
				}
			}
			return jobs
		})
		return
	}
	a.videoDropJob(ctx, j)
	u.Log("-> Ролик %s готов с попытки %d: %s.", label, tries, strings.Join(times, ", "))
}

var tmePostPartsRe = regexp.MustCompile(`^https://t\.me/([A-Za-z0-9_]{4,32})/(\d+)$`)

func (a *App) tguDownload(ctx context.Context, j VideoJob, dir string) (string, error) {
	m := tmePostPartsRe.FindStringSubmatch(j.Page)
	if m == nil {
		return "", errors.New("не ссылка на пост Telegram")
	}
	id, _ := strconv.Atoi(m[2])
	return a.TelegramUserDownloadVideo(ctx, j.UID, m[1], id, dir)
}

// videoAttach — ролик готов: запись пула получает video и video_local; превью — только состояние.
// Match both the stable item key and the page. Two videos can share a
// cover, and a stale download must never be attached to a different video.
func videoJobMatchesPoolItem(item jx.M, j VideoJob) bool {
	// Pending jobs created before the key change still carry a poster.
	// The exact provider and page prevent them from attaching to its neighbor.
	return j.Key != "" && (ContentItemKey(item) == j.Key || ContentImageKey(item) == j.Key) &&
		jx.Str(item, "video_via") == jobVia(j) && jx.Str(item, "video_page") == j.Page
}

// videoUpdateRecords follows a record across an atomic vote. If the item is
// still in the pool, a later vote copies the new state into history. Otherwise
// the job can finish against the liked record instead of losing its result.
func (u *U) videoUpdateRecords(j VideoJob, change func(jx.M) jx.M) error {
	found := false
	if _, err := u.PoolUpdate(func(pool []jx.M) []jx.M {
		changed := false
		for i, item := range pool {
			if videoJobMatchesPoolItem(item, j) {
				found = true
				if next := change(item); next != nil {
					pool[i] = next
					changed = true
				}
			}
		}
		if !changed {
			return nil
		}
		return pool
	}); err != nil {
		return err
	}
	if found {
		return nil
	}
	_, err := u.HistoryUpdate(func(h History) History {
		changed := false
		for _, collection := range config.ProposalCollections {
			for i, item := range h[collection] {
				if jx.Bool(item, "proposal_hidden") || jx.Bool(item, "content_deleted") || !videoJobMatchesPoolItem(item, j) {
					continue
				}
				if next := change(item); next != nil {
					h[collection][i] = next
					changed = true
				}
			}
		}
		if !changed {
			return nil
		}
		return h
	})
	return err
}

func (a *App) videoAttach(ctx context.Context, j VideoJob, local string) error {
	if videoIsPreviewKey(j.Key) {
		a.videoPreviewSave(ctx, j.Page, jx.M{"status": "done", "local": local, "error": "", "at": now()}, j.UID)
		return nil
	}
	u := a.User(ctx, j.UID, nil)
	return u.videoUpdateRecords(j, func(item jx.M) jx.M {
		return jx.Merge(item, jx.M{"video": local, "video_local": local, "video_unavailable": false, "video_error": "", "media_gone": false})
	})
}

func (a *App) videoDropJob(ctx context.Context, j VideoJob) {
	progress.Lock()
	delete(progress.m, progressKey(j.UID, j.Key))
	progress.Unlock()
	a.videoQueueUpdate(ctx, func(jobs []VideoJob) []VideoJob {
		out := []VideoJob{}
		for _, x := range jobs {
			if !(x.UID == j.UID && x.Key == j.Key) {
				out = append(out, x)
			}
		}
		return out
	})
}

// FloodWait applies to the account, not a video. Keep retry counters intact.
func deferTelegramJobs(jobs []VideoJob, uid string, next int64) []VideoJob {
	for i := range jobs {
		if jobs[i].UID == uid && jobVia(jobs[i]) == "tgu" && jobs[i].NextAt < next {
			jobs[i].NextAt = next
		}
	}
	return jobs
}

// videoJobFailed — повтор через минуту, потом ещё; после трёх — запись помечается недоступным видео.
func (a *App) videoJobFailed(ctx context.Context, u *U, j VideoJob, reason string, final bool) {
	tries := j.Tries + 1
	if final {
		tries = ytdlpTries
	}
	u.Log("-> Ролик не скачан (%d из %d): %s", tries, ytdlpTries, reason)
	preview := videoIsPreviewKey(j.Key)
	if preview && tries >= ytdlpTries {
		a.videoPreviewSave(ctx, j.Page, jx.M{"status": "failed", "error": reason}, j.UID)
		a.videoDropJob(ctx, j)
		return
	}
	if tries < ytdlpTries {
		if preview {
			a.videoPreviewSave(ctx, j.Page, jx.M{"status": "queued", "error": reason}, j.UID)
		}
		a.videoQueueUpdate(ctx, func(jobs []VideoJob) []VideoJob {
			for i := range jobs {
				if jobs[i].UID == j.UID && jobs[i].Key == j.Key {
					jobs[i].Tries, jobs[i].NextAt = tries, now()+int64(60*tries)
				}
			}
			return jobs
		})
		return
	}
	if err := u.videoUpdateRecords(j, func(item jx.M) jx.M {
		// A duplicate or older task cannot mark an already playable file unavailable.
		if jx.Str(item, "video") != "" && !jx.Bool(item, "video_unavailable") {
			return nil
		}
		return jx.Merge(item, jx.M{"video_unavailable": true, "video_error": trimRunes(reason, 300)})
	}); err != nil {
		u.Log("-> Не удалось сохранить ошибку скачивания: %v", err)
		a.videoQueueUpdate(ctx, func(jobs []VideoJob) []VideoJob {
			for i := range jobs {
				if jobs[i].UID == j.UID && jobs[i].Key == j.Key {
					jobs[i].NextAt = now()+60
				}
			}
			return jobs
		})
		return
	}
	a.videoDropJob(ctx, j)
}
