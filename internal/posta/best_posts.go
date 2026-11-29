package posta

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
	"time"

	"posta/internal/jx"
)

// ---- «Лучшие посты источника» ----

var BestPostsDays = []int{1, 7, 30}

const (
	bestResults    = 30
	bestTakeMax    = 20
	BestTakeVideos = 3
	bestTGPages    = 5
	bestVKRequests = 3
	bestCacheSecs  = 900
	bestPerDay     = 30
	bestText       = 300
)

func BestPostsSortsFor(platform string) []string {
	switch platform {
	case PlatformTelegram:
		return []string{"date", "likes", "views", "viral"}
	case PlatformVK:
		return []string{"date", "likes", "reposts", "comments", "views", "viral"}
	case PlatformOK:
		return []string{"date", "likes", "reposts", "comments", "viral"}
	}
	return []string{"date"}
}

func medianOrOne(v []float64) float64 {
	if m := Median(v); m != nil && *m > 0 {
		return *m
	}
	return 1
}

func numOrNil(v any) any {
	if v == nil {
		return nil
	}
	return jx.ToInt(v)
}

func sumReactions(v any) int64 {
	var s int64
	switch r := v.(type) {
	case map[string]int64:
		for _, n := range r {
			s += n
		}
	default:
		for _, n := range jx.ToMap(v) {
			s += jx.ToInt(n)
		}
	}
	return s
}

// BestPostsVirality — во сколько раз пост лучше обычного поста этого источника.
func BestPostsVirality(posts []jx.M) {
	if len(posts) == 0 {
		return
	}
	round2 := func(f float64) float64 { return float64(int64(f*100+0.5)) / 100 }
	if jx.Str(posts[0], "kind") == "telegram" {
		views, rates := make([]float64, len(posts)), make([]float64, len(posts))
		for i, p := range posts {
			views[i] = float64(jx.Int(p, "views"))
			if views[i] > 0 {
				rates[i] = float64(jx.Int(p, "likes")) / views[i]
			}
		}
		mv, mr := medianOrOne(views), medianOrOne(rates)
		for i, p := range posts {
			p["viral"] = round2((views[i]/mv + rates[i]/mr) / 2)
		}
		return
	}
	score := func(p jx.M) float64 {
		return float64(jx.Int(p, "likes") + 2*jx.Int(p, "reposts") + jx.Int(p, "comments"))
	}
	var all []float64
	for _, p := range posts {
		all = append(all, score(p))
	}
	m := medianOrOne(all)
	for _, p := range posts {
		p["viral"] = round2(score(p) / m)
	}
}

func bestPost(kind string, p jx.M, views, likes, reposts, comments any) jx.M {
	return jx.M{"kind": kind, "post_id": jx.Str(p, "post_id"), "image": jx.Str(p, "image"), "images": orStrs(jx.Strs(p, "images")), "video": jx.Str(p, "video"),
		"gallery": jx.Maps(p, "gallery"),
		"text":    jx.Str(p, "text"), "source": jx.Str(p, "source"), "url": jx.Str(p, "url"), "posted_at": jx.Int(p, "posted_at"),
		"views": numOrNil(views), "likes": numOrNil(likes), "reposts": numOrNil(reposts), "comments": numOrNil(comments)}
}

func (a *App) BestPostsFromTelegram(channel string, days int) []jx.M {
	cut := now() - int64(days)*86400
	var posts []jx.M
	var before int64
	for page := 0; page < bestTGPages; page++ {
		html := a.TelegramChannelPageCached(channel, before)
		blocks := TelegramPageBlocks(html)
		if len(blocks) == 0 {
			break
		}
		for _, p := range TelegramPostsFromHTML(html, jx.M{"id": channel, "name": SourceDisplayName(PlatformTelegram, channel)}, 1000, true, 0) {
			eng := jx.Map(p, "engagement")
			var views, likes any
			if eng != nil {
				views, likes = eng["views"], sumReactions(eng["reactions"])
			}
			posts = append(posts, bestPost("telegram", p, views, likes, nil, nil))
		}
		var minID, oldest int64 = 1 << 62, 1 << 62
		for _, b := range blocks {
			var id int64
			fmt.Sscan(b.ID, &id)
			minID = min(minID, id)
			oldest = min(oldest, TelegramPostTime(b.Content))
		}
		if oldest < cut || minID == before {
			break
		}
		before = minID
	}
	return posts
}

func (a *App) BestPostsFromVK(ctx context.Context, domain string, days int) []jx.M {
	cut := now() - int64(days)*86400
	var posts []jx.M
	for req := 0; req < bestVKRequests; req++ {
		items := a.VKWallItems(ctx, domain, 100, req*100)
		if len(items) == 0 {
			break
		}
		oldest := int64(1 << 62)
		for _, it := range items {
			oldest = min(oldest, jx.Int(it, "date"))
			if p := VKWallPost(it, SourceDisplayName(PlatformVK, domain), domain, true, 0); p != nil {
				posts = append(posts, bestPost("social", p, p["views"], p["likes"], p["reposts"], p["comments"]))
			}
		}
		if oldest < cut {
			break
		}
	}
	return posts
}

func (a *App) BestPostsFromOK(id string) []jx.M {
	list, _ := a.OKFetchPosts(id, OKPostsPerGroup, SourceDisplayName(PlatformOK, id))
	var out []jx.M
	for _, p := range list {
		out = append(out, bestPost("social", p, nil, p["likes"], p["reshares"], p["comments"]))
	}
	return out
}

func (u *U) BestPostsFromFeed(feed string) []jx.M {
	list, _ := u.RSSFetchPosts(feed, 100, "", false, true)
	var out []jx.M
	for _, p := range list {
		out = append(out, bestPost("feed", p, nil, nil, nil, nil))
	}
	return out
}

func (u *U) bestPostsCollect(platform, id string, days int) []jx.M {
	switch platform {
	case PlatformTelegram:
		return u.BestPostsFromTelegram(id, days)
	case PlatformVK:
		return u.BestPostsFromVK(u.Ctx, id, days)
	case PlatformOK:
		return u.BestPostsFromOK(id)
	}
	return u.BestPostsFromFeed(id)
}

func bestPostsMatching(posts []jx.M, typ, phrase string) []jx.M {
	var out []jx.M
	for _, p := range posts {
		imgs := len(jx.Strs(p, "images"))
		video := jx.Str(p, "video") != ""
		if (typ == "photo" && (imgs > 1 || video)) || (typ == "album" && imgs < 2) || (typ == "video" && !video) {
			continue
		}
		if phrase == "" || strings.Contains(strings.ToLower(jx.Str(p, "text")), strings.ToLower(phrase)) {
			out = append(out, p)
		}
	}
	return out
}

func bestPostsSort(posts []jx.M, by string) {
	key := func(p jx.M) float64 {
		switch by {
		case "likes", "reposts", "comments", "views":
			return float64(jx.Int(p, by))
		case "viral":
			return jx.Float(p, "viral")
		}
		return float64(jx.Int(p, "posted_at"))
	}
	sort.SliceStable(posts, func(i, j int) bool {
		if ki, kj := key(posts[i]), key(posts[j]); ki != kj {
			return ki > kj
		}
		return jx.Int(posts[i], "posted_at") > jx.Int(posts[j], "posted_at")
	})
}

func (a *App) bestPostToken(p jx.M) string {
	return a.Box.MAC(jx.Str(p, "source_key") + "|" + jx.Str(p, "post_id") + "|" + jx.Str(p, "image"))
}

// BestPosts — поиск: source, sort, sorts, posts. Модель не вызывается.
func (u *U) BestPosts(link string, days int, by, typ, phrase string) (jx.M, error) {
	if !contains(BestPostsDays, days) {
		return nil, Bad("Период: день, неделя или месяц.")
	}
	platform, id, err := u.SourceParseLink(link)
	if err != nil {
		return nil, err
	}
	if platform == PlatformVK && !u.VKCanRead(u.Ctx) {
		return nil, Bad("Сначала подключите VK на вкладке «Источники».")
	}
	sorts := BestPostsSortsFor(platform)
	if !contains(sorts, by) {
		by = "date"
	}
	cut := now() - int64(days)*86400
	var period []jx.M
	for _, p := range u.bestPostsCollect(platform, id, days) {
		if jx.Int(p, "posted_at") >= cut {
			period = append(period, p)
		}
	}
	// Виральность — относительно всех постов периода, а не отфильтрованных
	BestPostsVirality(period)
	found := bestPostsMatching(period, typ, phrase)
	bestPostsSort(found, by)
	key := SourceIDFor(platform, id)
	posts := []jx.M{}
	for _, p := range found[:min(len(found), bestResults)] {
		p["source_key"] = key
		p["token"] = u.bestPostToken(p)
		posts = append(posts, p)
	}
	return jx.M{"source": jx.M{"name": SourceDisplayName(platform, id), "platform": platform}, "sort": by, "sorts": sorts, "posts": posts}, nil
}

func (u *U) uaBestPostsResult(r jx.M) (jx.M, error) {
	posts := jx.Maps(r, "posts")
	kept := u.UAFilterPosts(posts)
	if len(posts) > 0 && len(kept) == 0 && u.UAFilterOn() {
		return nil, Bad("Источник украинский — в Posta недоступен.")
	}
	out := jx.Copy(r)
	out["posts"] = orMaps(kept)
	return out, nil
}

func orMaps(l []jx.M) []jx.M {
	if l == nil {
		return []jx.M{}
	}
	return l
}

// BestPostsSearch — поиск с кэшем на 15 минут.
func (u *U) BestPostsSearch(link string, days int, by, typ, phrase string) (jx.M, error) {
	h := sha1.Sum([]byte(strings.Join([]string{strings.TrimSpace(link), fmt.Sprint(days), by, typ, phrase}, "|")))
	key := "best:" + u.ID + ":" + hex.EncodeToString(h[:])
	var hit jx.M
	if u.CacheGet(u.Ctx, key, &hit) {
		r, err := u.uaBestPostsResult(hit)
		if err == nil {
			r["key"] = key
		}
		return r, err
	}
	if err := u.dailyQuota("best_posts", 1, bestPerDay, "Сегодня уже много поисков «Лучших постов»: попробуйте завтра (до %d в сутки)."); err != nil {
		return nil, err
	}
	res, err := u.BestPosts(strings.TrimSpace(link), days, by, typ, phrase)
	if err != nil {
		return nil, err
	}
	u.CacheSet(u.Ctx, key, res, bestCacheSecs*time.Second)
	r, err := u.uaBestPostsResult(jx.Unmarshal(jx.Marshal(res)))
	if err == nil {
		r["key"] = key
	}
	return r, err
}

// BestPostsPublic — выдача для страницы: без полного текста и адреса ролика.
func BestPostsPublic(r jx.M) jx.M {
	posts := []jx.M{}
	for _, p := range jx.Maps(r, "posts") {
		posts = append(posts, jx.M{"token": p["token"], "image": p["image"], "images": p["images"], "video": jx.Str(p, "video") != "",
			"text": trimRunes(jx.Str(p, "text"), bestText), "source_url": p["url"], "source_key": p["source_key"], "posted_at": p["posted_at"],
			"views": p["views"], "likes": p["likes"], "reposts": p["reposts"], "comments": p["comments"], "viral": jx.Float(p, "viral")})
	}
	return jx.M{"key": r["key"], "source": r["source"], "sort": r["sort"], "sorts": r["sorts"], "posts": posts}
}
