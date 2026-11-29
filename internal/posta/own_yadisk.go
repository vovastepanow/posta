package posta

import (
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"posta/internal/jx"
)

// ---- Яндекс Диск ----

var yadiskRe = regexp.MustCompile(`^https://((?:disk\.yandex\.(?:ru|com)|yadi\.sk))/d/([A-Za-z0-9_-]{4,})(?:[/?#]|$)`)

func YadiskPublicURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	m := yadiskRe.FindStringSubmatch(raw)
	if len(raw) > 300 || m == nil {
		return "", Bad("Нужна публичная ссылка на папку Яндекс Диска: disk.yandex.ru/d/… или yadi.sk/d/…")
	}
	return "https://" + m[1] + "/d/" + m[2], nil
}

func (a *App) yadiskAPI(query string, params url.Values) (jx.M, error) {
	r, err := a.FetchPublic("https://cloud-api.yandex.net/v1/disk/public/resources"+query+"?"+params.Encode(), FetchOpts{MaxBytes: 2 << 20, Timeout: 20 * time.Second})
	if err != nil {
		return nil, Bad("Яндекс Диск не ответил: попробуйте позже.")
	}
	data := jx.Unmarshal(r.Bytes)
	if data != nil && jx.Has(data, "error") {
		if r.Status == 404 {
			return nil, Bad("Папка не найдена: проверьте, что к ней открыт доступ по ссылке.")
		}
		msg := jx.Str(data, "message")
		if msg == "" {
			msg = jx.Str(data, "error")
		}
		return nil, Bad("Яндекс Диск ответил ошибкой: %s", msg)
	}
	if !r.OK || data == nil {
		return nil, Bad("Яндекс Диск не ответил: попробуйте позже.")
	}
	return data, nil
}

func (a *App) yadiskCaption(public, path string) string {
	d, err := a.yadiskAPI("/download", url.Values{"public_key": {public}, "path": {path}})
	if err != nil {
		return ""
	}
	r, err := a.FetchPublic(jx.Str(d, "href"), FetchOpts{MaxBytes: 64 << 10, Timeout: 15 * time.Second})
	if err != nil || !r.OK {
		return ""
	}
	return trimRunes(strings.TrimSpace(string(r.Bytes)), ownTextMax)
}

// OwnImportYadisk — картинки из публичной папки: до 100 за нажатие, продолжение — по смещению.
func (u *U) OwnImportYadisk(public string) (jx.M, error) {
	link, err := YadiskPublicURL(public)
	if err != nil {
		return nil, err
	}
	h := sha1.Sum([]byte(link))
	key := "yadisk:" + u.ID + ":" + hex.EncodeToString(h[:])
	offset := KV(u.App, u.Ctx, key, 0)
	d, err := u.yadiskAPI("", url.Values{"public_key": {link}, "limit": {fmt.Sprint(yadiskPerReq)}, "offset": {fmt.Sprint(offset)}})
	if err != nil {
		return nil, err
	}
	folder := jx.Map(d, "_embedded")
	total := int(jx.Int(folder, "total"))
	items := jx.Maps(folder, "items")
	txt := map[string]string{}
	images := 0
	for _, i := range items {
		name := jx.Str(i, "name")
		if jx.Str(i, "type") == "file" && strings.ToLower(filepath.Ext(name)) == ".txt" {
			txt[strings.TrimSuffix(name, filepath.Ext(name))] = jx.Str(i, "path")
		}
		if jx.Str(i, "media_type") == "image" {
			images++
		}
	}
	if err := u.ownQuotaTake(images); err != nil {
		return nil, err
	}
	started := time.Now()
	done, skipped := 0, 0
	var posts []jx.M
	errs := []string{}
	for _, it := range items {
		if time.Since(started) > yadiskSeconds*time.Second {
			break
		}
		done++
		if jx.Str(it, "type") != "file" {
			continue
		}
		switch jx.Str(it, "media_type") {
		case "video":
			skipped++
			continue
		case "image":
		default:
			continue
		}
		name := jx.Str(it, "name")
		err := func() error {
			dl, err := u.yadiskAPI("/download", url.Values{"public_key": {link}, "path": {jx.Str(it, "path")}})
			if err != nil {
				return err
			}
			b, err := u.FetchPublicImage(jx.Str(dl, "href"))
			if err != nil {
				return err
			}
			p, err := u.OwnStoreImage(b)
			if err != nil {
				return err
			}
			caption := ""
			if t, ok := txt[strings.TrimSuffix(name, filepath.Ext(name))]; ok {
				caption = u.yadiskCaption(link, t)
			}
			post, _ := u.OwnPostItem([]string{p}, caption, "Яндекс Диск", 0)
			posts = append(posts, post)
			return nil
		}()
		if err != nil && len(errs) < ownCSVMaxErrors {
			errs = append(errs, name+": "+err.Error())
		}
	}
	added := u.OwnAddToPool(posts)
	next := offset + done
	finished := next >= total
	if finished {
		next = 0
	}
	u.KVSet(u.Ctx, key, next, 30*24*time.Hour)
	return jx.M{"added": added, "processed": done, "total": total, "done": finished, "skipped": skipped, "errors": errs}, nil
}
