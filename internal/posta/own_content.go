package posta

import (
	"bytes"
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"image"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"posta/internal/imgx"
	"posta/internal/jx"
)

// «Свой контент», «Лучшие посты источника», X по ссылкам, «Зеркало» и API: посты кладутся в подборку без оценки моделью.

const (
	OwnMaxFiles     = 10
	ownCSVMaxBytes  = 1 << 20
	ownCSVMaxRows   = 100
	ownCSVMaxErrors = 10
	ownTextMax      = 4096
	ownDayFiles     = 1000
	yadiskPerReq    = 100
	yadiskSeconds   = 50
	apiRatePerHour  = 60
)

func (u *U) ownSourceKey() string { return "own:" + u.ID }

// OwnPostItem — запись пула для своего поста: media — адреса картинок в кэше (несколько — галерея).
func (u *U) OwnPostItem(media []string, text, label string, postedAt int64) (jx.M, error) {
	if len(media) == 0 {
		return nil, Bad("В посте нет картинки.")
	}
	text = trimRunes(strings.TrimSpace(text), ownTextMax)
	if postedAt <= 0 {
		postedAt = now()
	}
	item := jx.M{"image": media[0], "images": []string{media[0]}, "image_local": media[0], "video": "", "text": text, "captions": []string{text}, "description": text,
		"source": "Свой контент · " + label, "source_key": u.ownSourceKey(), "source_url": "", "posted_at": postedAt, "pooled_at": now(),
		"topic": u.CurrentTopic(), "relevance": 100, "rating": 100, "own": true}
	if len(media) > 1 {
		var g []jx.M
		for _, m := range media {
			g = append(g, jx.M{"image": m, "video": "", "image_local": m})
		}
		item["gallery"] = g
	}
	return item, nil
}

// OwnStoreImage — картинка в кэш медиа (ключ — пользователь и хэш содержимого).
func (u *U) OwnStoreImage(b []byte) (string, error) {
	if err := imgx.Validate(b); err != nil {
		return "", Bad("%s", err.Error())
	}
	h := sha1.Sum(b)
	_, format, err := image.DecodeConfig(bytes.NewReader(b))
	ext, ok := imageExt[format]
	if err != nil || !ok {
		return "", Bad("Неподдерживаемый формат изображения.")
	}
	name := MediaCacheName("own:"+u.ID+":"+hex.EncodeToString(h[:]), ext)
	// Reserve the private identity before the file becomes addressable.
	if err := u.registerPrivateMedia(name); err != nil {
		return "", err
	}
	return u.MediaWrite(name, b)
}

// OwnAddToPool — новые посты в начало подборки; уже известные пропускаются.
func (u *U) OwnAddToPool(items []jx.M) int {
	if len(items) == 0 {
		return 0
	}
	known := u.collectKnown()
	var fresh []jx.M
	for _, i := range items {
		if !candidateIsKnown(i, known) {
			fresh = append(fresh, i)
		}
	}
	if len(fresh) > 0 {
		u.PoolUpdate(func(pool []jx.M) []jx.M { return append(append([]jx.M{}, fresh...), pool...) })
		u.PoolItemsEnqueueVideos(u.Ctx, fresh, u.ID)
	}
	return len(fresh)
}

// ownQuotaTake — суточный лимит файлов: проверка до записи, чтобы отказ не тратил лимит.
func (u *U) ownQuotaTake(n int) error {
	return u.dailyQuota("own_files", n, ownDayFiles, "За сутки — не больше %d файлов: продолжите завтра.")
}

func (a *App) dailyQuotaFor(uid, name string, n, limit int, msg string) error {
	key := name + ":" + uid + ":" + time.Now().Format("2006-01-02")
	var err error
	KVUpdate(a, a.ctxOrBg(), key, 48*time.Hour, func(cur int, _ bool) *int {
		if cur+n > limit {
			err = Bad(msg, limit)
			return nil
		}
		cur += n
		return &cur
	})
	return err
}

func (u *U) dailyQuota(name string, n, limit int, msg string) error {
	return u.dailyQuotaFor(u.ID, name, n, limit, msg)
}

var videoNameRe = regexp.MustCompile(`(?i)\.(mp4|mov|webm|avi|mkv|m4v)$`)

// Upload — файл из запроса (временный путь на диске).
type Upload struct {
	Name, Path string
	Err        string
}

// OwnUpload — картинки: каждый файл — отдельный пост или один пост-альбом.
func (u *U) OwnUpload(files []Upload, text string, album bool) (jx.M, error) {
	if len(files) == 0 {
		return nil, Bad("Выберите файлы с картинками.")
	}
	if len(files) > OwnMaxFiles {
		return nil, Bad("За раз можно загрузить до %d файлов.", OwnMaxFiles)
	}
	if err := u.ownQuotaTake(len(files)); err != nil {
		return nil, err
	}
	type stored struct{ url, name string }
	var ok []stored
	errs := []string{}
	for _, f := range files {
		name := trimRunes(filepath.Base(f.Name), 60)
		if name == "" || name == "." {
			name = "файл"
		}
		err := func() error {
			if f.Err != "" {
				return Bad("%s", f.Err)
			}
			b, err := os.ReadFile(f.Path)
			if err != nil {
				return Bad("Не удалось загрузить файл.")
			}
			if videoNameRe.MatchString(name) || strings.HasPrefix(httpDetect(b), "video/") {
				return Bad("Видео пока не загружается: добавьте его через редактор поста.")
			}
			p, err := u.OwnStoreImage(b)
			if err != nil {
				return err
			}
			ok = append(ok, stored{p, name})
			return nil
		}()
		if err != nil {
			errs = append(errs, name+": "+err.Error())
		}
	}
	var items []jx.M
	if len(ok) > 0 && album {
		var urls []string
		for _, s := range ok {
			urls = append(urls, s.url)
		}
		label := ok[0].name
		if len(ok) > 1 {
			label = fmt.Sprintf("%d файлов", len(ok))
		}
		it, _ := u.OwnPostItem(urls, text, label, 0)
		items = append(items, it)
	} else {
		for _, s := range ok {
			it, _ := u.OwnPostItem([]string{s.url}, text, s.name, 0)
			items = append(items, it)
		}
	}
	return jx.M{"added": u.OwnAddToPool(items), "skipped": len(files) - len(ok), "errors": errs}, nil
}

func httpDetect(b []byte) string {
	if len(b) > 512 {
		b = b[:512]
	}
	return strings.ToLower(httpDetectContentType(b))
}

var httpDetectContentType = http.DetectContentType
