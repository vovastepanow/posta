package posta

import (
	"regexp"
	"sort"
	"strings"

	"posta/internal/jx"
	"posta/internal/llm"
)

// ---- Новости: дообогащение, дубли, подпись ----

const (
	rssEnrichPerFeed    = 10
	NewsEnrichPerPass   = 40
	newsDuplicateShare  = 0.6
	NewsDuplicateHours  = 48
	newsKeyWords        = 6
	NewsSiteMaxAgeHours = 48
)

var newsStopwords = []string{"это", "как", "что", "при", "для", "над", "под", "про", "его", "её", "их", "или", "так", "уже", "еще", "ещё", "там", "тут",
	"the", "and", "for", "with", "from", "that", "this"}

var nonLetterRe = regexp.MustCompile(`[^\p{L}]+`)

func NewsStoryWords(title string) []string {
	var out []string
	for _, w := range nonLetterRe.Split(strings.ToLower(title), -1) {
		if runeLen(w) >= 3 && !contains(newsStopwords, w) {
			out = append(out, w)
		}
	}
	return uniqueStrings(out)
}

// NewsSimilar — доля общих основ (5 букв) не меньше newsDuplicateShare.
func NewsSimilar(x, y []string) bool {
	st := func(l []string) map[string]bool {
		m := map[string]bool{}
		for _, w := range l {
			m[trimRunes(w, 5)] = true
		}
		return m
	}
	a, b := st(x), st(y)
	if len(a) == 0 || len(b) == 0 {
		return false
	}
	if len(a) > len(b) {
		a, b = b, a
	}
	common := 0
	for k := range a {
		if b[k] {
			common++
		}
	}
	return float64(common)/float64(len(a)+len(b)-common) >= newsDuplicateShare
}

func newsNeedsArticle(p jx.M) bool {
	if jx.Bool(p, "enriched") {
		return false
	}
	return jx.Str(p, "image") == "" || runeLen(jx.Str(p, "text")) < ArticleShortText
}

// NewsPostOutdated — у сайта свой max_age_hours, у остальных — ContentMaxAgeDays.
func NewsPostOutdated(p, entry jx.M) bool {
	if h := jx.Int(entry, "max_age_hours"); h > 0 {
		at := jx.Int(p, "posted_at")
		return at > 0 && now()-at > h*3600
	}
	return IsPostOutdated(jx.Int(p, "posted_at"), 0, ContentMaxAgeDays(false))
}

// NewsEnrichPosts — свежие записи дообогащаются со страницы статьи; без картинки после этого отбрасываются (кроме текстовых тем).
func (u *U) NewsEnrichPosts(posts []jx.M, entry jx.M) []jx.M {
	sortByPostedDesc(posts)
	budget := rssEnrichPerFeed
	var out []jx.M
	for _, p := range posts {
		if ArticleImageIsStub(jx.Str(p, "image")) {
			p["image"], p["images"] = "", []any{}
		}
		if (jx.Bool(p, "article_source") && !jx.Bool(p, "enriched")) || (newsNeedsArticle(p) && budget > 0 && (u.run == nil || u.run.NewsEnrichLeft > 0)) {
			if !jx.Bool(p, "article_source") {
				budget--
				if u.run != nil {
					u.run.NewsEnrichLeft--
				}
			}
			p = u.ArticleEnrich(p, false)
		}
		if jx.Str(p, "image") == "" && !(u.TopicsAcceptText(jx.Strs(entry, "topics")) && runeLen(jx.Str(p, "text")) >= 120) {
			continue
		}
		if jx.Str(p, "image") == "" {
			p["text_post"] = true
		}
		if jx.Bool(entry, "news") {
			p["news"] = true
			site := hostOf(jx.Str(p, "url"))
			if site == "" {
				site = hostOf(jx.Str(entry, "id"))
			}
			p["news_site"] = site
			first := strings.TrimSpace(strings.SplitN(jx.Str(p, "text"), "\n", 2)[0])
			w := NewsStoryWords(first)
			p["news_words"] = w[:min(len(w), newsKeyWords)]
		}
		out = append(out, p)
	}
	return out
}

var sentSplitRe = regexp.MustCompile(`([.!?])\s+`)

// NewsCaption — заголовок, выжимка (до трёх предложений) и «Источник: сайт — ссылка».
func NewsCaption(p jx.M) string {
	var lines []string
	for _, l := range strings.Split(jx.Str(p, "text"), "\n") {
		if l = strings.TrimSpace(l); l != "" && l != EmptyPostText {
			lines = append(lines, l)
		}
	}
	title := ""
	if len(lines) > 0 {
		title = lines[0]
	}
	excerpt := ""
	if len(lines) > 1 {
		excerpt = trimRunes(strings.TrimSpace(strings.Join(lines[1:], " ")), 400)
	}
	sents := strings.Split(sentSplitRe.ReplaceAllString(excerpt, "$1\x00"), "\x00")
	excerpt = strings.Join(sents[:min(3, len(sents))], " ")
	site := jx.Str(p, "news_site")
	if site == "" {
		site = hostOf(jx.Str(p, "url"))
	}
	link := jx.Str(p, "url")
	var b strings.Builder
	if title != "" {
		b.WriteString("**" + title + "**\n")
	}
	if excerpt != "" {
		b.WriteString(excerpt + "\n")
	}
	b.WriteString("Источник: " + site)
	if link != "" {
		b.WriteString(" — " + link)
	}
	return strings.TrimSpace(b.String())
}

// NewsExcerpt — выжимка новости своими словами (2–3 предложения) по тексту статьи.
func (u *U) NewsExcerpt(link string) (string, error) {
	if !strings.HasPrefix(link, "https://") {
		return "", Bad("Нужна ссылка на статью https://.")
	}
	body := strings.TrimSpace(jx.Str(u.ArticleEnrich(jx.M{"url": link}, false), "article_text"))
	if body == "" {
		return "", Bad("Не удалось прочитать статью, выжимка не сделана. Напишите текст вручную.")
	}
	if err := u.CaptionQuotaTake(); err != nil {
		return "", err
	}
	r, err := u.LLM.Generate(u.Ctx, &llm.Request{Role: llm.RoleText, MaxTokens: 240, Temperature: 0.3, UserID: u.ID,
		Prompt: u.prompt("article_summary", map[string]string{"text": trimRunes(body, 4000)})})
	if err != nil {
		return "", Bad("Модель не написала выжимку: попробуйте ещё раз.")
	}
	t := strings.Trim(strings.TrimSpace(r.Text), " \t\n\r\"«»")
	if t == "" {
		return "", Bad("Модель не написала выжимку: попробуйте ещё раз.")
	}
	return trimRunes(t, 400), nil
}

func sortByPostedDesc(posts []jx.M) {
	sort.SliceStable(posts, func(i, j int) bool {
		return jx.Int(posts[i], "posted_at") > jx.Int(posts[j], "posted_at")
	})
}
