package posta

import (
	"sort"
	"strconv"
	"strings"
	"time"

	"posta/internal/jx"
)

// ---- «Заполнить дыры» ----

// CalendarFreeSlots — свободные слоты расписания канала в [from, to), не раньше now+минута, без занятых очередью ±60 с.
func CalendarFreeSlots(c *Channel, queue []jx.M, from, to, nowTS int64) []int64 {
	s := ChannelSchedule(c)
	loc, _ := loadTZ(jx.Str(s, "tz"))
	slots := jx.Map(s, "slots")
	var taken []int64
	for _, p := range queue {
		if jx.Str(p, "channel") == c.ID {
			taken = append(taken, jx.Int(p, "publish_at"))
		}
	}
	sort.Slice(taken, func(i, j int) bool { return taken[i] < taken[j] })
	earliest := max(from, nowTS+minSecondsAhead)
	var out []int64
	d := time.Unix(from, 0).In(loc)
	for day := time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, loc); day.Unix() < to; day = day.AddDate(0, 0, 1) {
		for _, hm := range jx.ToStrs(slots[strconv.Itoa(isoWeekday(day))]) {
			var h, m int
			if _, err := fmtSscanHM(hm, &h, &m); err != nil {
				continue
			}
			at := time.Date(day.Year(), day.Month(), day.Day(), h, m, 0, 0, loc).Unix()
			if at < earliest || at >= to {
				continue
			}
			if !calendarSlotOccupied(taken, at) {
				out = append(out, at)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// taken is sorted; occupied includes both ends of the one-minute window.
func calendarSlotOccupied(taken []int64, at int64) bool {
	i := sort.Search(len(taken), func(i int) bool { return taken[i] >= at-60 })
	return i < len(taken) && taken[i] <= at+60
}

func fmtSscanHM(s string, h, m *int) (int, error) {
	parts := strings.SplitN(s, ":", 2)
	if len(parts) != 2 {
		return 0, Bad("время")
	}
	var err error
	if *h, err = strconv.Atoi(parts[0]); err != nil {
		return 0, err
	}
	*m, err = strconv.Atoi(parts[1])
	return 2, err
}

type FillSlot struct {
	At      int64
	Channel *Channel
	Best    bool
}

// CalendarPlanPick — на каждый слот лучший по relevance пост: без повтора в канале, без одинаковых картинок, без трёх видео подряд.
func (a *App) CalendarPlanPick(slots []FillSlot, candidates, history []jx.M, limit int) []jx.M {
	cands := append([]jx.M(nil), candidates...)
	sort.SliceStable(cands, func(i, j int) bool { return jx.Int(cands[i], "relevance") > jx.Int(cands[j], "relevance") })
	used := map[string]bool{}
	videoRun := map[string]int{}
	hashes := map[string]string{}
	repeats := indexCalendarRepeats(history)
	// Cache expensive readiness checks only for the lifetime of this plan.
	// CalendarFillApply still validates media before submitting.
	type candidateCheck struct {
		checked, valid, video bool
		key, image           string
		duplicate            map[string]bool
	}
	checks := make([]candidateCheck, len(cands))
	plan := []jx.M{}
	for _, slot := range slots {
		if len(plan) >= limit {
			break
		}
		cid := slot.Channel.ID
		for i, c := range cands {
			if c == nil {
				continue
			}
			check := &checks[i]
			if !check.checked {
				check.checked = true
				check.key = jx.Str(c, "item_key")
				if check.key == "" {
					check.key = ContentItemKey(c)
				}
				if check.key != "" && !calendarRequiresEditor(c) {
					_, err := a.calendarRecordMedia(c)
					check.valid = err == nil
				}
				if check.valid {
					check.image = ContentImageKey(c)
					check.video = PostItemHasVideo(c)
					check.duplicate = map[string]bool{}
				}
			}
			key, image, video := check.key, check.image, check.video
			if !check.valid || used[key] || video && videoRun[cid] >= fillMaxVideoRun {
				continue
			}
			duplicate, known := check.duplicate[cid]
			if !known {
				duplicate = a.calendarDuplicateIndexed(c, repeats[cid], hashes) != nil
				check.duplicate[cid] = duplicate
			}
			if duplicate {
				continue
			}
			used[key] = true
			if video {
				videoRun[cid]++
			} else {
				videoRun[cid] = 0
			}
			display := jx.Str(c, "display_image")
			if display == "" {
				display = image
			}
			plan = append(plan, jx.M{"slot_at": slot.At, "channel": cid, "channel_title": slot.Channel.ChatTitle, "item_key": key, "image": image, "display": display,
				"text": PostCaptionClean(jx.Str(c, "text")), "relevance": jx.Int(c, "relevance"), "format": jx.Str(c, "format"), "best": slot.Best})
			cands[i] = nil
			break
		}
	}
	return plan
}

// CalendarHistory — опубликованное за 60 дней и посты очереди (их картинки — по адресам источников).
func (u *U) CalendarHistory(queue []jx.M) []jx.M {
	var out []jx.M
	for _, p := range queue {
		out = append(out, jx.M{"channel": jx.Str(p, "channel"), "text": jx.Str(p, "text"), "at": jx.Int(p, "publish_at"), "url": "", "media_src": MediaSourcesOf(jx.Maps(p, "media"))})
	}
	return append(out, u.CalendarPublishedRecent()...)
}

// CalendarFillPlan — свободные слоты каналов в [from, to): лучшие часы канала первыми; с includeRest — и остальные.
func (u *U) CalendarFillPlan(channels []*Channel, from, to int64, includeRest bool, pool, queue []jx.M) []jx.M {
	history := u.CalendarHistory(queue)
	var slots []FillSlot
	for _, c := range channels {
		var best []int
		if r := u.ChannelReachCached(c); r != nil {
			best = r.Best
		}
		loc, _ := loadTZ(jx.Str(ChannelSchedule(c), "tz"))
		for _, at := range CalendarFreeSlots(c, queue, from, to, now()) {
			isBest := contains(best, time.Unix(at, 0).In(loc).Hour())
			if isBest || includeRest {
				slots = append(slots, FillSlot{at, c, isBest})
			}
		}
	}
	sort.SliceStable(slots, func(i, j int) bool {
		if slots[i].Best != slots[j].Best {
			return slots[i].Best
		}
		return slots[i].At < slots[j].At
	})
	return u.CalendarPlanPick(slots, pool, history, FillMaxPosts)
}
