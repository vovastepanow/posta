package posta

import (
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
)

// ---- Картинки в нескольких размерах: один ключ, оставляем самый большой вариант ----

var sizeSuffixRe = regexp.MustCompile(`[_-](?:s|m|x|y|w|z|small|medium|large|thumb|preview)(\.[a-z0-9]+)$`)
var sizeLetterRe = regexp.MustCompile(`[_-](s|m|x|y|z|w)\.[a-z0-9]+$`)
var thumbWordRe = regexp.MustCompile(`thumb|small|preview`)

func MediaFileKey(raw string) string {
	u, _ := url.Parse(raw)
	if u == nil {
		return raw
	}
	p, _ := url.PathUnescape(u.Path)
	p = strings.ToLower(p)
	name := sizeSuffixRe.ReplaceAllString(path.Base(p), "$1")
	if len(name) >= 16 {
		return name
	}
	return strings.ToLower(u.Host) + sizeSuffixRe.ReplaceAllString(p, "$1")
}

func MediaSizeScore(raw string) int {
	u, _ := url.Parse(raw)
	if u == nil {
		return 0
	}
	q := u.Query()
	for _, k := range []string{"w", "width", "size"} {
		if v := q.Get(k); v != "" {
			if n, err := strconv.Atoi(v); err == nil {
				return 1000 + n
			}
		}
	}
	name := strings.ToLower(path.Base(u.Path))
	if m := sizeLetterRe.FindStringSubmatch(name); m != nil {
		return map[string]int{"s": 100, "m": 200, "x": 300, "y": 400, "z": 500, "w": 600}[m[1]]
	}
	if thumbWordRe.MatchString(name) {
		return 10
	}
	return 1000
}

// MediaDedupeURLs — адреса без повторов файлов: остаётся самый большой вариант, порядок — первого вхождения.
func MediaDedupeURLs(urls []string) []string {
	best := map[string]string{}
	var order []string
	for _, u := range uniqueStrings(urls) {
		if u == "" {
			continue
		}
		k := MediaFileKey(u)
		cur, ok := best[k]
		if !ok {
			order = append(order, k)
			best[k] = u
			continue
		}
		a, b := MediaSizeScore(u), MediaSizeScore(cur)
		if a > b || (a == b && len(u) > len(cur)) {
			best[k] = u
		}
	}
	out := make([]string, 0, len(order))
	for _, k := range order {
		out = append(out, best[k])
	}
	return out
}
