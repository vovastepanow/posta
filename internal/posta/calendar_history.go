package posta

import (
	"context"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"posta/internal/jx"
)

var tgTextRe = regexp.MustCompile(`(?si)<div class="tgme_widget_message_text[^"]*"[^>]*>(.*?)</div>`)

func (a *App) channelHistoryFetch(name string) []jx.M {
	var posts []jx.M
	var before int64
	cut := now() - historyDays*86400
	for page := 0; page < historyPages; page++ {
		html := a.TelegramChannelPageCached(name, before)
		if html == "" {
			break
		}
		blocks := TelegramPageBlocks(html)
		if len(blocks) == 0 {
			break
		}
		var minID int64 = 1 << 62
		var minAt int64 = 1 << 62
		for i := len(blocks) - 1; i >= 0; i-- {
			b := blocks[i]
			id, _ := strconv.ParseInt(b.ID, 10, 64)
			minID = min(minID, id)
			at := TelegramPostTime(b.Content)
			if at > 0 {
				minAt = min(minAt, at)
			}
			if at < cut {
				continue
			}
			media := TelegramPostMedia(b.Content, 10)
			text := ""
			if m := tgTextRe.FindStringSubmatch(b.Content); m != nil {
				text = CleanHTMLText(m[1])
			}
			kind, thumb := "", ""
			if len(media) > 0 {
				kind, thumb = "photo", jx.Str(media[0], "image")
				for _, m := range media {
					if jx.Str(m, "video") != "" {
						kind = "video"
					}
				}
			}
			posts = append(posts, jx.M{"id": id, "at": at, "text": trimRunes(text, 600), "media": len(media), "thumb": thumb, "kind": kind,
				"url": "https://t.me/" + url.PathEscape(name) + "/" + b.ID})
		}
		if minAt == 1<<62 || minAt < cut {
			break
		}
		before = minID
	}
	return posts
}

// ChannelHistoryCached — история канала из кэша; устарела или нет — фоновое обновление. pending — данных ещё нет.
func (a *App) ChannelHistoryCached(name string, pending *bool) []jx.M {
	var cached struct {
		At    int64  `json:"at"`
		Posts []jx.M `json:"posts"`
	}
	have := a.KVGet(a.ctxOrBg(), "history:"+name, &cached)
	if have && now()-cached.At < historyCacheSecond {
		return cached.Posts
	}
	if a.jobDue("history_job:"+name, 2*time.Minute) {
		a.Go("channel-history", func(ctx context.Context) {
			a.KVSet(ctx, "history:"+name, jx.M{"at": now(), "posts": a.channelHistoryFetch(name)}, 2*24*time.Hour)
		})
	}
	if !have {
		*pending = true
	}
	return cached.Posts
}

// CalendarExternalPosts — посты, вышедшие в канале не через Posta, в виде отправленных постов календаря.
func (a *App) CalendarExternalPosts(channels []*Channel, sent []jx.M, pending *bool) []jx.M {
	out := []jx.M{}
	for _, c := range channels {
		name := strings.TrimPrefix(c.ChatUsername, "@")
		if !IsValidTelegramChannel(name) {
			continue
		}
		urls := map[string]bool{}
		var times []int64
		for _, e := range sent {
			if jx.Str(e, "channel") != c.ID {
				continue
			}
			if u := jx.Str(e, "url"); u != "" {
				urls[u] = true
			}
			t := jx.Int(e, "scheduled_for")
			if t == 0 {
				t = jx.Int(e, "at")
			}
			times = append(times, t)
		}
	posts:
		for _, p := range a.ChannelHistoryCached(name, pending) {
			if urls[jx.Str(p, "url")] {
				continue
			}
			for _, t := range times {
				if d := t - jx.Int(p, "at"); d <= 120 && d >= -120 {
					continue posts
				}
			}
			out = append(out, jx.M{"id": "", "at": jx.Int(p, "at"), "status": "sent", "text": trimRunes(jx.Str(p, "text"), 120), "full_text": jx.Str(p, "text"),
				"media": jx.Int(p, "media"), "kind": jx.Str(p, "kind"), "duration": 0, "poll": false, "url": jx.Str(p, "url"), "channel": c.ID,
				"channel_title": c.ChatTitle, "error": "", "external": true, "thumb": jx.Str(p, "thumb") != "", "thumb_url": jx.Str(p, "thumb")})
		}
	}
	return out
}
