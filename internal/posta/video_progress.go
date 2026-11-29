package posta

import (
	"context"
	"fmt"
	"sync"
	"time"

	"posta/internal/jx"
)

// ---- Прогресс скачивания (в памяти) ----

type videoProgress struct {
	Stage   string
	Percent *float64
	At      time.Time
}

var progress = struct {
	sync.Mutex
	m map[string]videoProgress
}{m: map[string]videoProgress{}}

var progressStages = map[string]string{"probe": "Получаю данные видео", "download": "Скачиваю", "merge": "Склеиваю", "convert": "Перекодирую", "telegram": "Скачиваю из Telegram"}

func progressKey(uid, key string) string { return uid + "|" + key }

func progressSave(j VideoJob, stage string, percent *float64) {
	progress.Lock()
	defer progress.Unlock()
	if percent != nil {
		p := float64(int(min(100, max(0, *percent))*10)) / 10
		percent = &p
	}
	progress.m[progressKey(j.UID, j.Key)] = videoProgress{stage, percent, time.Now()}
}

// VideoProgressPublic — {stage, label, percent, place}; nil — задачи нет.
func (a *App) VideoProgressPublic(ctx context.Context, uid, key string) jx.M {
	place := 0
	t := now()
	for _, j := range a.videoQueue(ctx) {
		if j.NextAt <= t {
			place++
		}
		if j.UID != uid || j.Key != key {
			continue
		}
		if wait := j.NextAt - t; wait > 0 {
			return jx.M{"stage": "retry", "label": fmt.Sprintf("Повтор через %d с", wait), "percent": nil, "place": 0}
		}
		progress.Lock()
		p, ok := progress.m[progressKey(uid, key)]
		progress.Unlock()
		if ok && time.Since(p.At) < 10*time.Minute {
			label := progressStages[p.Stage]
			if label == "" {
				label = "Скачиваю"
			}
			var pc any
			if p.Percent != nil {
				pc = *p.Percent
			}
			return jx.M{"stage": p.Stage, "label": label, "percent": pc, "place": 0}
		}
		label := "Сейчас начнётся"
		if place > 1 {
			label = fmt.Sprintf("В очереди: %d-й", place)
		}
		return jx.M{"stage": "queued", "label": label, "percent": nil, "place": place}
	}
	return nil
}

func progressTracker(j VideoJob) func(done, total int64, format string) {
	var formats []string
	return func(done, total int64, format string) {
		if !contains(formats, format) {
			formats = append(formats, format)
		}
		if total <= 0 {
			progressSave(j, "download", nil)
			return
		}
		part := min(1, float64(done)/float64(total))
		pc := 85 * part
		if len(formats) > 1 {
			pc = 85 + 12*part
		}
		stage := "download"
		if len(formats) > 1 && part >= 1 {
			stage = "merge"
		}
		progressSave(j, stage, &pc)
	}
}
