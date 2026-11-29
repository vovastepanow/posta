package posta

import (
	"context"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"posta/internal/jx"
)

type ReachPost struct {
	ID    int64
	At    int64
	Views *int64
}

var reachViewsRe = regexp.MustCompile(`tgme_widget_message_views">([^<]*)`)

func ChannelReachPostsFromHTML(page string) []ReachPost {
	var out []ReachPost
	for _, b := range TelegramPageBlocks(page) {
		id, _ := strconv.ParseInt(b.ID, 10, 64)
		p := ReachPost{ID: id, At: TelegramPostTime(b.Content)}
		if m := reachViewsRe.FindStringSubmatch(b.Content); m != nil {
			v := TelegramParseCounter(m[1])
			p.Views = &v
		}
		out = append(out, p)
	}
	return out
}

func medianInt(v []int64) int64 {
	if len(v) == 0 {
		return 0
	}
	s := append([]int64(nil), v...)
	sort.Slice(s, func(i, j int) bool { return s[i] < s[j] })
	n := len(s)
	if n%2 == 1 {
		return s[n/2]
	}
	return (s[n/2-1] + s[n/2] + 1) / 2
}

func isoWeekday(t time.Time) int {
	if d := int(t.Weekday()); d != 0 {
		return d
	}
	return 7
}

// Reach — охват по часам: hours (час → медиана), best (три лучших часа), days (1–7 → медиана), overall.
type Reach struct {
	Hours   map[int]int64 `json:"hours"`
	Best    []int         `json:"best"`
	Days    map[int]int64 `json:"days"`
	Overall int64         `json:"overall"`
	Posts   int           `json:"posts"`
	At      int64         `json:"at"`
}

func ChannelReachSummary(posts []ReachPost, tz string, at int64) *Reach {
	loc, _ := loadTZ(tz)
	byHour, byDay := map[int][]int64{}, map[int][]int64{}
	var all []int64
	for _, p := range posts {
		if p.Views == nil {
			continue
		}
		d := time.Unix(p.At, 0).In(loc)
		byHour[d.Hour()] = append(byHour[d.Hour()], *p.Views)
		byDay[isoWeekday(d)] = append(byDay[isoWeekday(d)], *p.Views)
		all = append(all, *p.Views)
	}
	if len(all) < reachMinPosts {
		return nil
	}
	r := &Reach{Hours: map[int]int64{}, Days: map[int]int64{}, Overall: medianInt(all), Posts: len(all), At: at}
	var best []int
	for h, v := range byHour {
		r.Hours[h] = medianInt(v)
		if r.Hours[h] > 0 {
			best = append(best, h)
		}
	}
	for d, v := range byDay {
		r.Days[d] = medianInt(v)
	}
	sort.Slice(best, func(i, j int) bool {
		if r.Hours[best[i]] != r.Hours[best[j]] {
			return r.Hours[best[i]] > r.Hours[best[j]]
		}
		return best[i] < best[j]
	})
	if len(best) > 3 {
		best = best[:3]
	}
	r.Best = orInts(best)
	return r
}

func orInts(l []int) []int {
	if l == nil {
		return []int{}
	}
	return l
}

// ChannelForecast — прогноз просмотров поста: медиана его часа; при ≥30 постах — поправка на день недели.
func ChannelForecast(r *Reach, at int64, tz string) *int64 {
	if r == nil {
		return nil
	}
	loc, _ := loadTZ(tz)
	d := time.Unix(at, 0).In(loc)
	hour, ok := r.Hours[d.Hour()]
	if !ok {
		return nil
	}
	factor := 1.0
	if day, ok := r.Days[isoWeekday(d)]; ok && r.Posts >= reachTrendPosts && r.Overall > 0 {
		factor = float64(day) / float64(r.Overall)
	}
	v := int64(float64(hour)*factor + 0.5)
	return &v
}

func (a *App) channelReachFetch(name string) []ReachPost {
	var posts []ReachPost
	var before int64
	cut := now() - reachDays*86400
	for page := 0; page < reachPages; page++ {
		html := a.TelegramChannelPageCached(name, before)
		if html == "" {
			break
		}
		batch := ChannelReachPostsFromHTML(html)
		if len(batch) == 0 {
			break
		}
		minID, minAt := batch[0].ID, batch[0].At
		for _, p := range batch {
			if p.At >= cut {
				posts = append(posts, p)
			}
			minID, minAt = min(minID, p.ID), min(minAt, p.At)
		}
		before = minID
		if minAt < cut {
			break
		}
	}
	return posts
}

func reachKey(name, tz string) string { return "reach:" + name + ":" + tz }

// ChannelReachRefresh — посчитать охват по сети и положить в кэш на 12 часов.
func (a *App) ChannelReachRefresh(name, tz string) *Reach {
	r := ChannelReachSummary(a.channelReachFetch(name), tz, now())
	a.KVSet(a.ctxOrBg(), reachKey(name, tz), jx.M{"at": now(), "data": r}, 7*24*time.Hour)
	return r
}

// jobDue — фоновая задача с ключом не чаще раза в period (true — пора, отметка поставлена).
func (a *App) jobDue(key string, period time.Duration) bool {
	started := false
	KVUpdate(a, a.ctxOrBg(), key, period*2, func(at int64, _ bool) *int64 {
		if at > 0 && now()-at < int64(period.Seconds()) {
			return nil
		}
		started = true
		t := now()
		return &t
	})
	return started
}

// ChannelReachCached — охват без ожидания сети: из кэша; устарел или нет — фоновое обновление.
func (a *App) ChannelReachCached(c *Channel) *Reach {
	name := strings.TrimPrefix(c.ChatUsername, "@")
	if !IsValidTelegramChannel(name) {
		return nil
	}
	tz := jx.Str(ChannelSchedule(c), "tz")
	var cached struct {
		At   int64  `json:"at"`
		Data *Reach `json:"data"`
	}
	have := a.KVGet(a.ctxOrBg(), reachKey(name, tz), &cached)
	if have && now()-cached.At < reachCacheSeconds {
		return cached.Data
	}
	if a.jobDue("reach_job:"+name+":"+tz, reachJobSeconds*time.Second) {
		a.Go("reach", func(context.Context) { a.ChannelReachRefresh(name, tz) })
	}
	return cached.Data
}
