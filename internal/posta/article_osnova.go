package posta

import (
	"html"
	"net/url"
	"regexp"
	"strings"
	"time"

	xhtml "golang.org/x/net/html"

	"posta/internal/jx"
)

// ---- Osnova (vc.ru, dtf.ru): данные из открытого API content?id= ----

var osnovaHosts = map[string]string{"vc.ru": "api.vc.ru", "dtf.ru": "api.dtf.ru"}

var (
	osnovaIDRe     = regexp.MustCompile(`/(\d{5,12})(?:-|/|$)`)
	osnovaWWWRe    = regexp.MustCompile(`^(?:www|m)\.`)
	osnovaRedirRe  = regexp.MustCompile(`redirect\?(?:[^"]*&)?to=([^&]+)`)
	uuidRe         = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	pCloseRe       = regexp.MustCompile(`(?i)</p>`)
	nbspRe         = regexp.MustCompile("[ \t\r\f\v ]+")
)

func osnovaText(h string) string {
	t := html.UnescapeString(tagRe.ReplaceAllString(brRe.ReplaceAllString(h, "\n"), ""))
	return strings.TrimSpace(nbspRe.ReplaceAllString(t, " "))
}

func osnovaLinks(h string) []any {
	out := []any{}
	doc, err := xhtml.Parse(strings.NewReader(h))
	if err != nil {
		return out
	}
	var walk func(*xhtml.Node)
	walk = func(n *xhtml.Node) {
		if n.Type == xhtml.ElementNode && n.Data == "a" {
			for _, attr := range n.Attr {
				if attr.Key != "href" {
					continue
				}
				href := attr.Val
				if r := osnovaRedirRe.FindStringSubmatch(href); r != nil {
					if d, err := url.QueryUnescape(r[1]); err == nil {
						href = d
					}
				}
				u, err := url.Parse(href)
				if err != nil || u.Hostname() == "" || u.User != nil ||
					(u.Scheme != "https" && u.Scheme != "http") || len(href) > 2048 {
					break
				}
				var labelHTML strings.Builder
				for c := n.FirstChild; c != nil; c = c.NextSibling {
					_ = xhtml.Render(&labelHTML, c)
				}
				if label := osnovaText(labelHTML.String()); label != "" {
					out = append(out, []any{label, u.String()})
				}
				break
			}
			return
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
	return out
}

func osnovaParagraphs(h string) []jx.M {
	var out []jx.M
	for _, c := range pCloseRe.Split(h, -1) {
		t := osnovaText(c)
		if t == "" {
			continue
		}
		out = append(out, jx.M{"type": "p", "text": t, "links": osnovaLinks(c)})
	}
	return out
}

func osnovaImage(img jx.M) jx.M {
	d := jx.Map(img, "data")
	uuid := jx.Str(d, "uuid")
	if !uuidRe.MatchString(uuid) {
		return nil
	}
	return jx.M{"src": "https://leonardo.osnova.io/" + uuid + "/-/resize/1300/", "width": jx.Int(d, "width"), "height": jx.Int(d, "height")}
}

func osnovaCover(raw []jx.M) jx.M {
	for _, onlyCover := range []bool{true, false} {
		for _, b := range raw {
			if jx.Str(b, "type") != "media" || jx.Bool(b, "cover") != onlyCover {
				continue
			}
			for _, it := range jx.Maps(jx.Map(b, "data"), "items") {
				if img := osnovaImage(jx.Map(it, "image")); img != nil {
					return img
				}
			}
		}
	}
	return nil
}

func osnovaBlocks(raw []jx.M, link string) []jx.M {
	out := []jx.M{}
	for _, b := range raw {
		d := jx.Map(b, "data")
		switch jx.Str(b, "type") {
		case "text":
			out = append(out, osnovaParagraphs(jx.Str(d, "text"))...)
		case "header":
			if t := osnovaText(jx.Str(d, "text")); t != "" {
				out = append(out, jx.M{"type": "h", "text": t, "links": osnovaLinks(jx.Str(d, "text"))})
			}
		case "list":
			items := []any{}
			for _, i := range jx.List(d, "items") {
				if t := osnovaText(jx.ToStr(i)); t != "" {
					items = append(items, jx.M{"text": t, "links": osnovaLinks(jx.ToStr(i))})
				}
			}
			out = append(out, jx.M{"type": "list", "items": items})
		case "quote":
			if t := osnovaText(jx.Str(d, "text")); t != "" {
				out = append(out, jx.M{"type": "quote", "text": t, "links": osnovaLinks(jx.Str(d, "text"))})
			}
		case "media":
			items := jx.Maps(d, "items")
			if len(items) == 0 {
				out = append(out, jx.M{"type": "unsupported"})
			}
			for _, it := range items {
				if img := osnovaImage(jx.Map(it, "image")); img != nil && jx.Str(it, "type") != "video" && !jx.Has(it, "video") {
					img["type"], img["caption"] = "image", osnovaText(jx.Str(it, "title"))
					out = append(out, img)
				} else {
					out = append(out, jx.M{"type": "unsupported"})
				}
			}
		case "video":
			out = append(out, jx.M{"type": "video", "title": osnovaText(jx.Str(d, "title")), "url": link})
		case "osnovaEmbed":
			e := jx.Map(jx.Map(d, "osnovaEmbed"), "data")
			if t := osnovaText(jx.Str(e, "title")); t != "" {
				out = append(out, jx.M{"type": "embed", "title": t, "description": osnovaText(jx.Str(e, "description"))})
			} else {
				out = append(out, jx.M{"type": "unsupported"})
			}
		case "delimiter":
			// A visual separator carries no original text or attachment.
		default:
			out = append(out, jx.M{"type": "unsupported"})
		}
	}
	return out
}

func osnovaLead(raw, blocks []jx.M) string {
	lead := ""
	for _, b := range raw {
		if jx.Str(b, "type") == "text" && jx.Bool(b, "cover") {
			if ps := osnovaParagraphs(jx.Str(jx.Map(b, "data"), "text")); len(ps) > 0 {
				if lead = jx.Str(ps[0], "text"); lead != "" {
					break
				}
			}
		}
	}
	if lead == "" {
		for _, b := range blocks {
			if jx.Str(b, "type") == "p" {
				lead = jx.Str(b, "text")
				break
			}
		}
	}
	if runeLen(lead) <= 400 {
		return lead
	}
	cut := trimRunes(lead, 400)
	if i := strings.LastIndex(cut, " "); i > 0 {
		cut = cut[:i]
	}
	return strings.TrimRight(cut, " ") + "…"
}

func osnovaWordCount(blocks []jx.M) int {
	n := 0
	for _, b := range blocks {
		t := ""
		switch jx.Str(b, "type") {
		case "list":
			var items []string
			for _, it := range jx.Maps(b, "items") {
				items = append(items, jx.Str(it, "text"))
			}
			t = strings.Join(items, " ")
		case "image", "video", "embed":
		default:
			t = jx.Str(b, "text")
		}
		n += len(strings.Fields(t))
	}
	return n
}

// OsnovaFromAPI — ответ content?id= → статья общего вида; nil — не статья.
func OsnovaFromAPI(body []byte, link string) jx.M {
	res := jx.Map(jx.Unmarshal(body), "result")
	if res == nil || res["blocks"] == nil {
		return nil
	}
	raw := jx.Maps(res, "blocks")
	blocks := osnovaBlocks(raw, link)
	words := osnovaWordCount(blocks)
	reactions := int64(0)
	for _, c := range jx.Maps(jx.Map(res, "reactions"), "counters") {
		reactions += jx.Int(c, "count")
	}
	counters := jx.Map(res, "counters")
	return jx.M{"title": osnovaText(jx.Str(res, "title")), "lead": osnovaLead(raw, blocks), "cover": osnovaCover(raw),
		"rubric": osnovaText(jx.Str(jx.Map(res, "subsite"), "name")), "author": osnovaText(jx.Str(jx.Map(res, "author"), "name")),
		"published": jx.Int(res, "date"), "words": words, "minutes": max(1, (words+90)/180),
		"counters": jx.M{"views": jx.Int(counters, "views"), "comments": jx.Int(counters, "comments"), "likes": reactions}, "blocks": blocks}
}

// OsnovaArticle — статья vc.ru / dtf.ru по адресу; nil — не Osnova или не вышло.
func (a *App) OsnovaArticle(link string, force bool) jx.M {
	u, err := url.Parse(link)
	if err != nil {
		return nil
	}
	host := osnovaWWWRe.ReplaceAllString(strings.ToLower(u.Hostname()), "")
	api, ok := osnovaHosts[host]
	if !ok {
		return nil
	}
	m := osnovaIDRe.FindStringSubmatch(u.Path)
	if m == nil {
		return nil
	}
	key := "osnova:v2:" + host + ":" + m[1]
	var cached struct {
		Data jx.M `json:"data"`
	}
	if !force && a.CacheGet(a.ctxOrBg(), key, &cached) {
		return cached.Data
	}
	HostThrottle(api, time.Second)
	r, err := a.FetchPublic("https://"+api+"/v2.10/content?id="+m[1], FetchOpts{MaxBytes: articleMaxBytes, Timeout: 10 * time.Second})
	var data jx.M
	ttl := time.Hour
	if err == nil && r.OK && r.Status != 206 {
		if data = OsnovaFromAPI(r.Bytes, link); data != nil {
			ttl = articleCacheTTL
		}
	}
	a.CacheSet(a.ctxOrBg(), key, jx.M{"data": data}, ttl)
	return data
}
