package posta

import (
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"posta/internal/jx"
)

// ---- Расписание канала: слоты по дням недели в часовом поясе пользователя ----

const (
	schedMaxJitter      = 30
	schedMaxSlotsPerDay = 24
	schedSearchDays     = 60
	schedBusySeconds    = 60
)

var hhmmStrictRe = regexp.MustCompile(`^([01]\d|2[0-3]):[0-5]\d$`)

func loadTZ(name string) (*time.Location, string) {
	if name != "" {
		if l, err := time.LoadLocation(name); err == nil {
			return l, name
		}
	}
	return time.Local, systemTZName()
}

// systemTZName — имя часового пояса сервера (Asia/Yekaterinburg), а не «Local».
func systemTZName() string {
	if tz := os.Getenv("TZ"); tz != "" {
		return tz
	}
	if b, err := os.ReadFile("/etc/timezone"); err == nil && strings.TrimSpace(string(b)) != "" {
		return strings.TrimSpace(string(b))
	}
	if p, err := filepath.EvalSymlinks("/etc/localtime"); err == nil {
		if i := strings.Index(p, "zoneinfo/"); i >= 0 {
			return p[i+9:]
		}
	}
	return "UTC"
}

// ChannelSchedule — расписание канала с проверкой и значениями по умолчанию.
func ChannelSchedule(c *Channel) jx.M {
	s := c.Schedule
	_, tz := loadTZ(jx.Str(s, "tz"))
	slots := jx.M{}
	for day, times := range jx.Map(s, "slots") {
		d, err := strconv.Atoi(day)
		if err == nil && d >= 1 && d <= 7 && len(jx.ToList(times)) > 0 {
			slots[day] = jx.ToStrs(times)
		}
	}
	return jx.M{"tz": tz, "jitter": min(schedMaxJitter, max(0, int(jx.Int(s, "jitter")))), "slots": slots}
}

var scheduleSlotsSplitRe = regexp.MustCompile(`[\s,;]+`)

// ChannelScheduleSave — проверить и сохранить расписание.
func (u *U) ChannelScheduleSave(channelID string, sched jx.M) (jx.M, error) {
	c := u.Channel(channelID)
	if c == nil {
		return nil, Conflict("Такого канала нет.")
	}
	_, tz := loadTZ(jx.Str(sched, "tz"))
	jit := jx.Float(sched, "jitter")
	if jit != float64(int(jit)) || jit < 0 || jit > schedMaxJitter {
		return nil, Bad("Случайный сдвиг — целое число минут от 0 до %d.", schedMaxJitter)
	}
	slots := jx.M{}
	for day, times := range jx.Map(sched, "slots") {
		d, err := strconv.Atoi(day)
		if err != nil || d < 1 || d > 7 {
			return nil, Bad("День недели — число от 1 (пн) до 7 (вс).")
		}
		var list []string
		if s, ok := times.(string); ok {
			list = scheduleSlotsSplitRe.Split(strings.TrimSpace(s), -1)
		} else {
			list = jx.ToStrs(times)
		}
		var clean []string
		for _, t := range list {
			t = strings.TrimSpace(t)
			if t == "" {
				continue
			}
			if !hhmmStrictRe.MatchString(t) {
				return nil, Bad("Время «%s» нужно писать как ЧЧ:ММ, например 10:00.", t)
			}
			clean = append(clean, t)
		}
		clean = uniqueStrings(clean)
		sort.Strings(clean)
		if len(clean) > schedMaxSlotsPerDay {
			return nil, Bad("В день — не больше %d слотов.", schedMaxSlotsPerDay)
		}
		if len(clean) > 0 {
			slots[strconv.Itoa(d)] = clean
		}
	}
	saved := jx.M{"tz": tz, "jitter": int(jit), "slots": slots}
	if err := u.ChannelUpdateField(channelID, "schedule", saved); err != nil {
		return nil, err
	}
	c.Schedule = saved
	return ChannelSchedule(c), nil
}

// ChannelNextSlot — ближайший свободный слот не раньше after; (slot_at, publish_at со сдвигом) или nil.
func (a *App) ChannelNextSlot(c *Channel, after int64, queue []jx.M) jx.M {
	s := ChannelSchedule(c)
	slots := jx.Map(s, "slots")
	if len(slots) == 0 {
		return nil
	}
	loc, _ := loadTZ(jx.Str(s, "tz"))
	floor := max(after, now()+int64(a.TInt("min_delay")))
	var busy []int64
	for _, p := range queue {
		if jx.Str(p, "channel") == c.ID && contains([]string{"queued", "sending", "telegram"}, jx.Str(p, "status")) {
			at := jx.Int(p, "slot_at")
			if !jx.Has(p, "slot_at") || at == 0 {
				at = jx.Int(p, "publish_at")
			}
			busy = append(busy, at)
		}
	}
	jitter := int(jx.Int(s, "jitter"))
	start := time.Unix(floor, 0).In(loc)
	start = time.Date(start.Year(), start.Month(), start.Day(), 0, 0, 0, 0, loc)
	for d := 0; d <= schedSearchDays; d++ {
		day := start.AddDate(0, 0, d)
		wd := int(day.Weekday())
		if wd == 0 {
			wd = 7
		}
		for _, hm := range jx.ToStrs(slots[strconv.Itoa(wd)]) {
			var h, m int
			fmt.Sscanf(hm, "%d:%d", &h, &m)
			at := time.Date(day.Year(), day.Month(), day.Day(), h, m, 0, 0, loc).Unix()
			if at < floor {
				continue
			}
			taken := false
			for _, b := range busy {
				if b-at <= schedBusySeconds && at-b <= schedBusySeconds {
					taken = true
				}
			}
			if taken {
				continue
			}
			shift := int64(0)
			if jitter > 0 {
				shift = int64(rand.Intn(2*jitter+1)-jitter) * 60
			}
			return jx.M{"slot_at": at, "publish_at": max(floor, at+shift)}
		}
	}
	return nil
}
