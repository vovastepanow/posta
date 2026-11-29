package posta

import (
	"strings"

	"posta/internal/jx"
)

// BestPostPoolItem — картинки и ролик в кэш, запись пула как у сборщика.
func (u *U) BestPostPoolItem(p jx.M, withVideo bool) (jx.M, error) {
	var remote []string
	for _, s := range append([]string{jx.Str(p, "image")}, jx.Strs(p, "images")...) {
		if strings.HasPrefix(s, "https://") && !contains(remote, s) {
			remote = append(remote, s)
		}
	}
	for _, f := range jx.Maps(p, "gallery") {
		if s := jx.Str(f, "image"); strings.HasPrefix(s, "https://") && !contains(remote, s) {
			remote = append(remote, s)
		}
	}
	type cached struct{ image, local string }
	var got []cached
	for _, s := range remote[:min(len(remote), 4)] {
		b, err := u.FetchPublicImage(s)
		if err != nil {
			continue
		}
		if l := u.MediaStoreImage(s, b); l != "" {
			got = append(got, cached{s, l})
		}
	}
	if len(got) == 0 {
		return nil, Bad("Картинка не скачалась.")
	}
	video := jx.Str(p, "video")
	videoLocal := ""
	if withVideo && video != "" {
		videoLocal = u.MediaStoreVideo(video, "", false, nil)
	}
	text := jx.Str(p, "text")
	if text == EmptyPostText {
		text = ""
	}
	via, page := "", ""
	if video != "" && videoLocal == "" {
		if v := VideoPageVia(jx.Str(p, "url")); v != "" {
			via, page = v, jx.Str(p, "url")
		}
	}
	images := append([]string(nil), remote...)
	local := map[string]string{}
	for _, c := range got {
		local[c.image] = c.local
	}
	gallery := bestPostGallery(p, images, local)
	if len(gallery) > 0 && videoLocal != "" {
		for _, f := range gallery {
			if jx.Str(f, "video") == video {
				f["video_local"] = videoLocal
				break
			}
		}
	}
	videoURL := ""
	if videoLocal != "" {
		videoURL = video
	}
	src := jx.Str(p, "source_url")
	if src == "" {
		src = jx.Str(p, "url")
	}
	return jx.M{"image": got[0].image, "images": images, "image_local": got[0].local, "video": videoURL, "video_local": videoLocal, "video_via": via, "video_page": page,
		"gallery": gallery, "text": text, "captions": []string{text}, "description": text, "source": jx.Str(p, "source"), "source_key": jx.Str(p, "source_key"),
		"source_url": src, "posted_at": jx.Int(p, "posted_at"), "pooled_at": now(), "topic": u.CurrentTopic(), "relevance": 100, "rating": 100, "picked": true}, nil
}

// bestPostGallery preserves every source attachment even when only a few
// images were downloaded into the server cache.
func bestPostGallery(p jx.M, images []string, local map[string]string) []jx.M {
	files := jx.Maps(p, "gallery")
	if len(files) == 0 {
		for _, img := range images {
			files = append(files, jx.M{"image": img, "video": ""})
		}
	}
	out := make([]jx.M, 0, len(files))
	for _, f := range files {
		img, video := jx.Str(f, "image"), jx.Str(f, "video")
		if !strings.HasPrefix(img, "https://") && !strings.HasPrefix(video, "https://") {
			continue
		}
		item := jx.M{"image": img, "video": video}
		if l := local[img]; l != "" {
			item["image_local"] = l
		}
		out = append(out, item)
	}
	if len(out) < 2 {
		return []jx.M{}
	}
	return out
}

// BestPostsTake — выбранные посты из кэшированной выдачи → в подборку.
func (u *U) BestPostsTake(key string, tokens []string) (int, error) {
	if !strings.HasPrefix(key, "best:"+u.ID+":") {
		return 0, Bad("Результаты поиска не найдены: выполните поиск снова.")
	}
	var hit jx.M
	if !u.CacheGet(u.Ctx, key, &hit) {
		return 0, Bad("Результаты поиска устарели: выполните поиск снова.")
	}
	tokens = uniqueStrings(tokens)
	if len(tokens) == 0 || len(tokens) > bestTakeMax {
		return 0, Bad("Выберите от 1 до %d постов.", bestTakeMax)
	}
	byToken := map[string]jx.M{}
	for _, p := range jx.Maps(hit, "posts") {
		byToken[u.bestPostToken(p)] = p
	}
	var items []jx.M
	videos := 0
	for _, t := range tokens {
		p, ok := byToken[t]
		if !ok {
			return 0, Bad("Пост не найден в результатах: обновите поиск.")
		}
		withVideo := jx.Str(p, "video") != "" && videos < BestTakeVideos
		it, err := u.BestPostPoolItem(p, withVideo)
		if err != nil {
			continue
		}
		if withVideo && jx.Str(it, "video_local") != "" {
			videos++
		}
		items = append(items, it)
	}
	if len(items) == 0 {
		return 0, Bad("Картинки выбранных постов не скачались: попробуйте другие посты.")
	}
	return u.OwnAddToPool(items), nil
}
