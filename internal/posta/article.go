package posta

import (
	"strings"
	"time"

	"posta/internal/jx"
)

// Страница статьи новостного сайта: картинка, описание и основной текст — для записей RSS без картинки или с коротким анонсом.
// vc.ru и dtf.ru — из API Osnova, остальные сайты — из страницы.

const (
	articleMaxBytes  = 8 << 20
	articleCacheTTL  = 3 * 24 * time.Hour
	ArticleShortText = 200
	articleGapChars  = 700
)

func articleApplyOsnova(post jx.M, a jx.M, link string) jx.M {
	post["article"] = jx.M{"title": a["title"], "lead": a["lead"], "cover": a["cover"], "rubric": a["rubric"], "author": a["author"],
		"minutes": a["minutes"], "words": a["words"], "site": hostOf(link)}
	body := articleBodyText(jx.Maps(a, "blocks"))
	post["article_text"] = body
	if body == "" {
		// A lead is presentation metadata, not the body of the article.
		body = jx.Str(a, "lead")
		post["text_incomplete"] = true
	} else {
		delete(post, "text_incomplete")
	}
	post["text"] = strings.TrimSpace(strings.Join([]string{jx.Str(a, "title"), body}, "\n\n"))
	eng := jx.M{"source": "osnova"}
	for k, v := range jx.Map(a, "counters") {
		eng[k] = v
	}
	post["engagement"] = eng
	cover := jx.Str(jx.Map(a, "cover"), "src")
	img := jx.Str(post, "image")
	if cover != "" && (img == "" || ArticleImageIsStub(img)) {
		post["image"], post["images"] = cover, []any{cover}
	} else if ArticleImageIsStub(img) {
		post["image"], post["images"] = "", []any{}
	}
	if jx.Int(post, "posted_at") == 0 && jx.Int(a, "published") > 0 {
		post["posted_at"] = jx.Int(a, "published")
	}
	post["enriched"] = true
	return post
}

// ArticleEnrich — картинка и текст со страницы статьи (кэш 3 суток, неудача — час). Не вышло — запись как была.
func (a *App) ArticleEnrich(post jx.M, force bool) jx.M {
	link := jx.Str(post, "url")
	if !strings.HasPrefix(link, "https://") {
		return post
	}
	if os := a.OsnovaArticle(link, force); os != nil {
		return articleApplyOsnova(jx.Copy(post), os, link)
	}
	key := "article:v5:" + sha1Short(link, 40)
	var data *articleData
	var cached struct {
		Data *articleData `json:"data"`
	}
	if !force && a.CacheGet(a.ctxOrBg(), key, &cached) {
		data = cached.Data
	} else {
		HostThrottle(hostOf(link), time.Second)
		r := a.RSSGet(link, articleMaxBytes, 10*time.Second, HTTPUA)
		ttl := time.Hour
		if r.OK && r.Status != 206 {
			page := articleDecode(r.Bytes, r.Type)
			resolved := r.URL
			if googleNewsURL(resolved) {
				resolved = a.googleNewsOriginal(resolved, page)
				if resolved != "" {
					r = a.RSSGet(resolved, articleMaxBytes, 10*time.Second, HTTPUA)
					if r.OK && r.Status != 206 {
						resolved = r.URL
						page = articleDecode(r.Bytes, r.Type)
					} else {
						page = ""
					}
				} else {
					page = ""
				}
			}
			if page != "" {
				d := articleParse(page)
				if d.ArticleText != "" {
					d.SourceURL = resolved
					data, ttl = &d, articleCacheTTL
				}
			}
		}
		a.CacheSet(a.ctxOrBg(), key, jx.M{"data": data}, ttl)
	}
	if data == nil {
		return post
	}
	return articleApplyData(post, data)
}

func articleApplyData(post jx.M, data *articleData) jx.M {
	post = jx.Copy(post)
	if data.SourceURL != "" {
		post["url"] = data.SourceURL
	}
	if jx.Str(post, "image") == "" && data.Image != "" {
		post["image"], post["images"] = data.Image, []any{data.Image}
	}
	if data.ArticleText != "" {
		post["article_text"] = data.ArticleText
		if jx.Bool(post, "article_source") && runeLen(data.ArticleText) > runeLen(jx.Str(post, "text")) {
			title := strings.TrimSpace(strings.SplitN(jx.Str(post, "text"), "\n", 2)[0])
			if title != "" && !strings.HasPrefix(data.ArticleText, title) {
				post["text"] = title + "\n\n" + data.ArticleText
			} else {
				post["text"] = data.ArticleText
			}
		}
	}
	desc := data.Description
	if ArticleIsKeywordList(desc) {
		desc = ""
	}
	if t := jx.Str(post, "text"); t == "" || runeLen(t) < ArticleShortText {
		nt := strings.TrimSpace(strings.TrimSpace(t+"\n") + desc)
		if t == "" {
			nt = strings.TrimSpace(desc)
		}
		if nt == "" {
			nt = EmptyPostText
		}
		post["text"] = nt
	}
	if jx.Int(post, "posted_at") == 0 && data.Published > 0 {
		post["posted_at"] = data.Published
	}
	post["enriched"] = true
	return post
}

// ArticleBlocksFor — статья для читалки: у vc.ru/dtf.ru — блоки API, у остальных — абзацы текста.
func (a *App) ArticleBlocksFor(link string) jx.M {
	if os := a.OsnovaArticle(link, false); os != nil {
		return os
	}
	text := strings.TrimSpace(jx.Str(a.ArticleEnrich(jx.M{"url": link}, false), "article_text"))
	if text == "" {
		return nil
	}
	return jx.M{"title": "", "lead": "", "cover": nil, "rubric": "", "author": "", "published": 0, "words": 0, "minutes": 1, "counters": jx.M{}, "blocks": articlePlainBlocks(text)}
}
