package posta

import (
	"image"
	"os"
	"strings"
	"time"

	"posta/internal/config"
	"posta/internal/imgx"
	"posta/internal/jx"
)

// ---- Галерея поста ----

const galleryCacheMaxFiles = 4

func galleryPrepareImage(data []byte) []byte {
	w, h, ok := imgx.Size(data)
	_, format, _ := image.DecodeConfig(strings.NewReader(string(data)))
	if !ok || format == "gif" || (max(w, h) <= 1600 && len(data) <= 600*1024) {
		return data
	}
	if j := imgx.Shrink(data, 1600, 85, true); len(j) < len(data) {
		return j
	}
	return data
}

// galleryMainIndex skips exactly one already handled media entry. Several
// different videos may share the same cover image.
func galleryMainIndex(gallery []jx.M, mainImage string) int {
	if mainImage == "" && len(gallery) > 0 {
		return 0
	}
	for i, f := range gallery {
		if jx.Str(f, "image") == mainImage {
			return i
		}
	}
	return -1
}

// Match the actual attachment, not only its poster. A photo and several
// distinct videos can share a poster URL.
func galleryRecordMainIndex(gallery []jx.M, record jx.M) int {
	image, video := ContentImageKey(record), jx.Str(record, "video")
	for i, f := range gallery {
		if jx.Str(f, "image") == image && jx.Str(f, "video") == video {
			return i
		}
	}
	return -1
}

// GalleryCacheFiles — кэширует файлы галереи, кроме главного.
func (u *U) GalleryCacheFiles(gallery []jx.M, mainImage string) []jx.M {
	done := 0
	main := galleryMainIndex(gallery, mainImage)
	for i, f := range gallery {
		if !u.Alive() || done >= galleryCacheMaxFiles {
			break
		}
		if i == main {
			continue
		}
		image, video := jx.Str(f, "image"), jx.Str(f, "video")
		needImage := image != "" && u.MediaExisting(jx.Str(f, "image_local")) == ""
		needVideo := video != "" && u.MediaExisting(jx.Str(f, "video_local")) == ""
		if !needImage && !needVideo {
			continue
		}
		done++
		if needImage {
			if b := u.HTTPMediaGet(image, 20*time.Second); b != nil && len(b) <= config.MaxImageBytes {
				gallery[i]["phash"] = ImagePhash(b)
				gallery[i]["image_local"] = u.MediaStoreImage(image, galleryPrepareImage(b))
			}
		}
		if needVideo {
			if file := u.DownloadVideoTemp(video, config.VideoMaxBytes, nil); file != "" {
				gallery[i]["video_local"] = u.CacheDownloadedVideo(video, file)
				os.Remove(file)
			}
		}
	}
	return gallery
}

// CachePoolGalleries — догружает недостающие файлы, а не только полностью
// некэшированные альбомы. Compare the original gallery before applying the
// result so a concurrent edit or download cannot be overwritten.
func (u *U) CachePoolGalleries(limit int) int {
	type galleryUpdate struct {
		before string
		after  []jx.M
	}
	todo := map[string]galleryUpdate{}
	attempted := 0
	for _, it := range u.Pool() {
		if !u.Alive() || attempted >= limit {
			break
		}
		g := jx.Maps(it, "gallery")
		if len(g) < 2 {
			continue
		}
		key := ContentItemKey(it)
		if key == "" {
			continue
		}
		missing := false
		main := galleryMainIndex(g, ContentImageKey(it))
		for i, f := range g {
			if i == main {
				continue
			}
			if (jx.Str(f, "image") != "" && u.MediaExisting(jx.Str(f, "image_local")) == "") ||
				(jx.Str(f, "video") != "" && u.MediaExisting(jx.Str(f, "video_local")) == "") {
				missing = true
				break
			}
		}
		if !missing {
			continue
		}
		attempted++
		before := string(jx.Marshal(g))
		after := u.GalleryCacheFiles(g, ContentImageKey(it))
		if before != string(jx.Marshal(after)) {
			todo[key] = galleryUpdate{before, after}
		}
	}
	if len(todo) == 0 {
		return 0
	}
	changed := 0
	if _, err := u.PoolUpdate(func(pool []jx.M) []jx.M {
		for _, it := range pool {
			if update, ok := todo[ContentItemKey(it)]; ok && string(jx.Marshal(jx.Maps(it, "gallery"))) == update.before {
				it["gallery"] = update.after
				changed++
			}
		}
		if changed == 0 {
			return nil
		}
		return pool
	}); err != nil {
		u.Log("Не удалось сохранить кэш галерей: %v", err)
		return 0
	}
	u.Log("Кэш галерей: обработано записей: %d.", changed)
	return changed
}
