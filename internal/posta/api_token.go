package posta

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strings"
	"time"

	"posta/internal/jx"
)

// ---- API: пост в подборку по токену (Make, n8n, свои скрипты) ----

func sha256Hex(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

// APITokenCreate — новый токен (хранится только sha256; сам токен показывается один раз).
func (u *U) APITokenCreate() string {
	token := randHex(24)
	u.KVSet(u.Ctx, "api_token:"+u.ID, sha256Hex(token), 0)
	return token
}

func (u *U) APITokenRevoke()      { u.KVDelete(u.Ctx, "api_token:"+u.ID) }
func (u *U) APITokenExists() bool { return u.KVRaw(u.Ctx, "api_token:"+u.ID) != nil }

var apiTokenRe = regexp.MustCompile(`^[a-f0-9]{48}$`)

// APITokenUser — пользователь по токену или "".
func (a *App) APITokenUser(ctx context.Context, token string) string {
	if !apiTokenRe.MatchString(token) {
		return ""
	}
	var key string
	a.DB.Pool.QueryRow(ctx, `SELECT key FROM kv WHERE key LIKE 'api_token:%' AND value = to_jsonb($1::text)`, sha256Hex(token)).Scan(&key)
	return strings.TrimPrefix(key, "api_token:")
}

// APIRateTake — не больше 60 запросов в час.
func (u *U) APIRateTake() bool {
	key := "api_rate:" + u.ID + ":" + time.Now().Format("2006010215")
	n, _ := KVUpdate(u.App, u.Ctx, key, 2*time.Hour, func(n int, _ bool) *int { n++; return &n })
	return n <= apiRatePerHour
}

// APIAddPost — text и image_url или image_urls (до 10).
func (u *U) APIAddPost(in jx.M) (jx.M, error) {
	var urls []string
	if l := jx.Strs(in, "image_urls"); len(l) > 0 {
		urls = l
	} else if s := jx.Str(in, "image_url"); s != "" {
		urls = []string{s}
	}
	var clean []string
	for _, s := range urls {
		if s = strings.TrimSpace(s); s != "" {
			clean = append(clean, s)
		}
	}
	if len(clean) == 0 {
		return nil, Bad("Нужна ссылка на картинку: image_url или image_urls.")
	}
	if len(clean) > OwnMaxFiles {
		return nil, Bad("Картинок не больше %d.", OwnMaxFiles)
	}
	var media []string
	for _, s := range clean {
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
	text, _ := in["text"].(string)
	it, err := u.OwnPostItem(media, text, "API", 0)
	if err != nil {
		return nil, err
	}
	return jx.M{"added": u.OwnAddToPool([]jx.M{it})}, nil
}
