package posta

import (
	"path/filepath"

	"posta/internal/config"
	"posta/internal/jx"
)

// ---- 18+ и «Жесть» ----

func (u *U) AdultAllowed() bool {
	if !u.TBool("adult_available") {
		return false
	}
	var ok bool
	u.DB.Pool.QueryRow(u.Ctx, `SELECT adult_allowed FROM users WHERE id = $1`, u.ID).Scan(&ok)
	return ok
}

// TopicIsRestricted — тема 18+ или «Жесть»: по реестру или по словам.
func (a *App) TopicIsRestricted(topic string) bool {
	if topic == "" {
		return false
	}
	return a.TopicIsNSFW(topic) || TopicIsAdult(topic)
}

// ContentIsAdult — запись 18+ или «Жесть».
func (a *App) ContentIsAdult(r jx.M) bool {
	if jx.Bool(r, "source_sensitive") || jx.Bool(r, "nsfw") {
		return true
	}
	if len(contentSafetyLabels(r["tags"])) > 0 || len(contentSafetyLabels(r["safety"])) > 0 {
		return true
	}
	if a.TopicIsRestricted(jx.Str(r, "topic")) {
		return true
	}
	return jx.Str(r, "board") != "" && contains(DvachBoardTags(jx.Str(r, "board")), DvachAdultTag)
}

// Public content uses a stricter safety gate than an owner's private pool.
func (a *App) publicContentExcluded(post jx.M) bool {
	return len(jx.ToStrs(post["safety"])) > 0 || a.ContentIsAdult(post)
}

const ContentLewdHumorTag = "adult.lewd_humor"

// ContentAdultBlocked — настройка 18+ действует одинаково во всех темах.
// Соответствие теме отдельно проверяется полным анализом.
func (u *U) ContentAdultBlocked(r jx.M, topic string) bool {
	if !u.ContentIsAdult(jx.Defaults(r, jx.M{"topic": topic})) {
		return false
	}
	return u.contentAdultBlocked(r, topic, u.AdultAllowed())
}

func (a *App) contentAdultBlocked(r jx.M, topic string, allowed bool) bool {
	return !allowed && a.ContentIsAdult(jx.Defaults(r, jx.M{"topic": topic}))
}

// ContentRecordByMedia — запись пользователя, у которой этот адрес — картинка, видео или их копия.
func (u *U) ContentRecordByMedia(src string) jx.M {
	if src == "" {
		return nil
	}
	lists := [][]jx.M{u.Pool()}
	h := u.History()
	for _, c := range config.HistoryCollections {
		lists = append(lists, h[c])
	}
	for _, list := range lists {
		for _, r := range list {
			if contains(jx.Strs(r, "images"), src) {
				return r
			}
			for _, f := range append([]jx.M{r}, jx.Maps(r, "gallery")...) {
				for _, field := range []string{"image", "video", "image_local", "video_local"} {
					if jx.Str(f, field) == src {
						return r
					}
				}
			}
		}
	}
	return nil
}

func (u *U) TopicSaveDenied(topic string) string {
	if !u.AdultAllowed() && u.TopicIsRestricted(topic) {
		return "Темы 18+ и «Жесть» недоступны."
	}
	return ""
}

// PublishMediaDenied — отказ опубликовать медиа (текст) или "".
func (u *U) PublishMediaDenied(items []jx.M) string {
	adultOK := u.AdultAllowed()
	for _, it := range items {
		src := jx.Str(it, "src")
		if jx.Str(it, "upload") != "" || src == "" {
			continue
		}
		if path := u.MediaPath(src); path != "" && !u.CachedMediaAllowed(u.Ctx, u.ID, filepath.Base(path)) {
			return "Файл недоступен для этого аккаунта."
		}
		r := u.ContentRecordByMedia(src)
		if r == nil {
			continue
		}
		if u.UARecordHidden(r) {
			return "В посте есть украинский материал — публиковать нельзя."
		}
		if !adultOK && u.ContentIsAdult(r) {
			return "В посте есть материал 18+ или «Жесть» — такое через Posta публиковать нельзя."
		}
	}
	return ""
}
