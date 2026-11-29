package posta

import (
	"regexp"
	"strings"
	"time"

	"posta/internal/jx"
)

// ---- X (Twitter): отдельные твиты по ссылке ----

const (
	xLinksMax    = 20
	xLinksPerDay = 100
)

var xStatusRe = regexp.MustCompile(`(?i)^https?://(?:www\.|mobile\.)?(?:x|twitter)\.com/[A-Za-z0-9_]{1,15}/status(?:es)?/(\d{1,20})(?:[/?#]|$)`)

func XStatusID(link string) string {
	if m := xStatusRe.FindStringSubmatch(strings.TrimSpace(link)); m != nil {
		return m[1]
	}
	return ""
}

type xTweet struct {
	Text     string
	PostedAt int64
	Images   []string
	VideoURL string
	HasVideo bool
}

func (a *App) xFetchPost(id string) (*xTweet, error) {
	r, err := a.FetchPublic("https://cdn.syndication.twimg.com/tweet-result?id="+id+"&token=x", FetchOpts{MaxBytes: 2 << 20})
	var data jx.M
	if err == nil && r.OK {
		data = jx.Unmarshal(r.Bytes)
	}
	if data == nil {
		return nil, Bad("Твит не найден, закрыт или X временно не отвечает.")
	}
	t := &xTweet{Text: strings.TrimSpace(jx.Str(data, "text"))}
	if ts, err := time.Parse(time.RFC3339, jx.Str(data, "created_at")); err == nil {
		t.PostedAt = ts.Unix()
	}
	var video jx.M
	for _, m := range jx.Maps(data, "mediaDetails") {
		switch jx.Str(m, "type") {
		case "photo":
			if s := jx.Str(m, "media_url_https"); strings.HasPrefix(s, "https://pbs.twimg.com/") {
				t.Images = append(t.Images, s)
			}
		case "video", "animated_gif":
			if video == nil {
				video = m
			}
		}
	}
	poster := jx.Str(video, "media_url_https")
	if !strings.HasPrefix(poster, "https://pbs.twimg.com/") {
		poster = ""
	}
	t.HasVideo = video != nil || jx.Has(data, "video")
	if len(t.Images) == 0 && poster != "" {
		t.Images = []string{poster}
	}
	if len(t.Images) == 0 && !t.HasVideo {
		return nil, Bad("В посте нет картинки или видео.")
	}
	if video != nil {
		rate := int64(-1)
		for _, v := range jx.Maps(jx.Map(video, "video_info"), "variants") {
			u := jx.Str(v, "url")
			if jx.Str(v, "content_type") == "video/mp4" && strings.HasPrefix(u, "https://video.twimg.com/") && jx.Int(v, "bitrate") > rate {
				t.VideoURL, rate = u, jx.Int(v, "bitrate")
			}
		}
	}
	return t, nil
}

func (u *U) xPostItem(link string, t *xTweet) (jx.M, error) {
	var media []string
	for _, s := range t.Images[:min(len(t.Images), OwnMaxFiles)] {
		b, err := u.FetchPublicImage(s)
		if err != nil {
			return nil, err
		}
		p, err := u.OwnStoreImage(b)
		if err != nil {
			return nil, err
		}
		media = append(media, p)
	}
	item, err := u.OwnPostItem(media, t.Text, "X", t.PostedAt)
	if err != nil {
		return nil, err
	}
	item["source_url"], item["url"] = link, link
	local := ""
	if t.VideoURL != "" {
		local = u.MediaStoreVideo(t.VideoURL, "", false, nil)
	}
	if local != "" {
		item["video"], item["video_local"] = local, local
	} else if t.HasVideo {
		item["video_via"], item["video_page"] = "ytdlp", link
	}
	return item, nil
}

// XImportLinks — импорт твитов: ошибка одной ссылки не останавливает остальные.
func (u *U) XImportLinks(links []string) (jx.M, error) {
	var clean []string
	for _, l := range links {
		if l = strings.TrimSpace(l); l != "" {
			clean = append(clean, l)
		}
	}
	if len(clean) == 0 {
		return nil, Bad("Вставьте ссылки на твиты, по одной в строке.")
	}
	if len(clean) > xLinksMax {
		return nil, Bad("За раз — не больше %d ссылок на твиты.", xLinksMax)
	}
	if err := u.dailyQuota("x_links", len(clean), xLinksPerDay, "За сутки — не больше %d ссылок на твиты: продолжите завтра."); err != nil {
		return nil, err
	}
	var items []jx.M
	errs := [][]string{}
	for _, link := range clean {
		err := func() error {
			id := XStatusID(link)
			if id == "" {
				return Bad("не похоже на ссылку на твит: x.com/имя/status/номер")
			}
			t, err := u.xFetchPost(id)
			if err != nil {
				return err
			}
			item, err := u.xPostItem(link, t)
			if err != nil {
				return err
			}
			if u.UAItemBlocked(item) != "" {
				return Bad("украинский твит — в Posta не принимаем")
			}
			items = append(items, item)
			return nil
		}()
		if err != nil {
			errs = append(errs, []string{link, err.Error()})
		}
	}
	added := u.OwnAddToPool(items)
	return jx.M{"added": added, "skipped": len(clean) - added, "errors": errs}, nil
}
