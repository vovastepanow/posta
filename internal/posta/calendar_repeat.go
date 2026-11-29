package posta

import (
	"crypto/sha1"
	"encoding/hex"
	"os"
	"regexp"
	"strings"

	"posta/internal/config"
	"posta/internal/jx"
)

var (
	repeatURLRe   = regexp.MustCompile(`https?://\S+`)
	repeatPunctRe = regexp.MustCompile(`[^\p{L}\p{N}\s]+`)
)

// CalendarTextKey — текст для сравнения повторов: без ссылок, знаков и регистра; короткий — "".
func CalendarTextKey(text string) string {
	t := strings.ToLower(text)
	t = collapseSpaces(repeatPunctRe.ReplaceAllString(repeatURLRe.ReplaceAllString(t, " "), " "))
	if runeLen(t) < repeatTextMin {
		return ""
	}
	h := sha1.Sum([]byte(t))
	return "text:" + hex.EncodeToString(h[:])
}

func (u *U) CalendarPublishedRecent() []jx.M {
	rows, err := u.DB.Pool.Query(u.Ctx, `SELECT at, data FROM published WHERE user_id = $1 AND at >= $2 ORDER BY at DESC LIMIT 500`, u.ID, now()-repeatDays*86400)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []jx.M
	for rows.Next() {
		var at int64
		var raw []byte
		if rows.Scan(&at, &raw) == nil {
			m := orEmpty(jx.Unmarshal(raw))
			m["at"] = at
			out = append(out, m)
		}
	}
	return out
}

func (a *App) calendarImageHash(src string, cache map[string]string) string {
	if h, ok := cache[src]; ok {
		return h
	}
	h := ""
	if p := a.MediaPath(src); p != "" {
		if b, err := os.ReadFile(p); err == nil {
			h = ImagePhash(b)
		}
	}
	cache[src] = h
	return h
}

type calendarRepeatRecord struct {
	textKey string
	media   []string
	at      int64
	url     string
}

type calendarRepeatIndex map[string][]calendarRepeatRecord

func indexCalendarRepeats(published []jx.M) calendarRepeatIndex {
	index := calendarRepeatIndex{}
	for _, p := range published {
		channel := jx.Str(p, "channel")
		index[channel] = append(index[channel], calendarRepeatRecord{
			textKey: CalendarTextKey(jx.Str(p, "text")),
			media:   jx.Strs(p, "media_src"),
			at:      jx.Int(p, "at"),
			url:     jx.Str(p, "url"),
		})
	}
	return index
}

// CalendarDuplicateOf — в этом канале за 60 дней уже выходил пост с тем же текстом или той же/близкой картинкой: {at, url} или nil.
func (a *App) CalendarDuplicateOf(item jx.M, channelID string, published []jx.M, hashes map[string]string) jx.M {
	return a.calendarDuplicateIndexed(item, indexCalendarRepeats(published)[channelID], hashes)
}

// CalendarDuplicateChecker shares the history index and image hashes for
// all checks in one request. The returned function is used sequentially.
func (a *App) CalendarDuplicateChecker(published []jx.M) func(jx.M, string) jx.M {
	index, hashes := indexCalendarRepeats(published), map[string]string{}
	return func(item jx.M, channelID string) jx.M {
		return a.calendarDuplicateIndexed(item, index[channelID], hashes)
	}
}

func (a *App) calendarDuplicateIndexed(item jx.M, published []calendarRepeatRecord, hashes map[string]string) jx.M {
	text := jx.Str(item, "text")
	if text == "" {
		text = jx.Str(item, "full_text")
	}
	key := CalendarTextKey(text)
	image := jx.Str(item, "image")
	if image == "" {
		image = jx.Str(item, "display_image")
	}
	hash := ""
	if image != "" {
		hash = a.calendarImageHash(image, hashes)
	}
	for _, p := range published {
		hit := func() jx.M { return jx.M{"at": p.at, "url": p.url} }
		if key != "" && key == p.textKey {
			return hit()
		}
		for _, src := range p.media {
			if image != "" && src == image {
				return hit()
			}
			if hash != "" {
				if other := a.calendarImageHash(src, hashes); other != "" && PhashDistance(hash, other) <= config.PhashSameDistance {
					return hit()
				}
			}
		}
	}
	return nil
}
