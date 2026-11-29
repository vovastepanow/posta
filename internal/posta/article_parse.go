package posta

import (
	"bytes"
	"encoding/json"
	"html"
	"io"
	"net/url"
	"regexp"
	"strings"

	xhtml "golang.org/x/net/html"
	"golang.org/x/net/html/charset"

	"posta/internal/jx"
)

var articleStripTags = map[string]bool{"script": true, "style": true, "noscript": true, "nav": true, "header": true, "footer": true, "aside": true,
	"form": true, "figure": true, "figcaption": true, "iframe": true, "button": true, "svg": true}

// The frequently used metadata properties have a bounded, immutable regexp cache.
func articleMetaPatterns(property string) [2]*regexp.Regexp {
	q := regexp.QuoteMeta(property)
	return [2]*regexp.Regexp{
		regexp.MustCompile(`(?i)<meta[^>]+(?:property|name)=["']` + q + `["'][^>]*content=["']([^"']*)["']`),
		regexp.MustCompile(`(?i)<meta[^>]+content=["']([^"']*)["'][^>]*(?:property|name)=["']` + q + `["']`),
	}
}

var articleMetaCache = func() map[string][2]*regexp.Regexp {
	cache := make(map[string][2]*regexp.Regexp)
	for _, property := range []string{"og:image", "twitter:image", "article:published_time", "og:description", "description", "og:title", "title"} {
		cache[property] = articleMetaPatterns(property)
	}
	return cache
}()

func articleMeta(page, property string) string {
	patterns, ok := articleMetaCache[property]
	if !ok {
		patterns = articleMetaPatterns(property)
	}
	for _, re := range patterns {
		if m := re.FindStringSubmatch(page); m != nil {
			return strings.TrimSpace(html.UnescapeString(m[1]))
		}
	}
	return ""
}

var coverStubRe = regexp.MustCompile(`^https://api\.(?:vc|dtf)\.ru/[^?]*/cover/`)

// ArticleImageIsStub — обложка-заглушка с заголовком (vc.ru, dtf.ru): не картинка.
func ArticleImageIsStub(u string) bool { return coverStubRe.MatchString(u) }

func articleImage(page string) string {
	for _, p := range []string{"og:image", "twitter:image"} {
		u := articleMeta(page, p)
		if strings.HasPrefix(u, "https://") && !ArticleImageIsStub(u) {
			if _, err := url.Parse(u); err == nil {
				return u
			}
		}
	}
	return ""
}

var compactTimeRe = regexp.MustCompile(`^(\d{4})(\d{2})(\d{2})T(\d{2})(\d{2})$`)

func articlePublished(page string) int64 {
	raw := articleMeta(page, "article:published_time")
	if m := compactTimeRe.FindStringSubmatch(raw); m != nil {
		raw = m[1] + "-" + m[2] + "-" + m[3] + "T" + m[4] + ":" + m[5] + ":00Z"
	}
	return ParseFeedTime(raw)
}

var blockClassRe = regexp.MustCompile(`(?i)(text|content|body|article|paragraph)`)
var articleSpaceRe = regexp.MustCompile(`[ \t\r\f\v]+`)

// articleSemanticText preserves short paragraphs, headings and lists inside an article.
func articleSemanticText(page string) string {
	doc, err := xhtml.Parse(strings.NewReader(page))
	if err != nil {
		return ""
	}
	best := ""
	bestPriority := 0
	var visit func(*xhtml.Node)
	visit = func(n *xhtml.Node) {
		classes := ""
		for _, a := range n.Attr {
			if a.Key == "class" {
				classes = " " + a.Val + " "
			}
		}
		priority := 0
		if n.Data == "article" {
			priority = 1
		}
		if strings.Contains(classes, " article__body ") || strings.Contains(classes, " article-formatted-body ") {
			priority = 2
		}
		if strings.Contains(classes, " article_text_wrapper ") {
			priority = 3
		}
		if n.Type == xhtml.ElementNode && priority > 0 {
			var parts []string
			var collect func(*xhtml.Node)
			collect = func(c *xhtml.Node) {
				if c.Type == xhtml.ElementNode {
					if articleStripTags[c.Data] {
						return
					}
					// Exclude related-story and metadata widgets embedded in article wrappers.
					for _, a := range c.Attr {
						if a.Key == "data-testid" && a.Val == "topic-list" ||
							a.Key == "data-block" && a.Val == "promoList" ||
							a.Key == "data-print-layout" && a.Val == "hide" ||
							a.Key == "class" && strings.Contains(a.Val, "MetadataStrip") {
							return
						}
					}
					if c.Data == "div" {
						for _, a := range c.Attr {
							if a.Key == "class" && (strings.Contains(" "+a.Val+" ", " article__text ") || strings.Contains(" "+a.Val+" ", " doc-text-block__paragraph ")) {
								if t := strings.TrimSpace(nodeText(c)); t != "" {
									parts = append(parts, t)
								}
								return
							}
						}
					}
					switch c.Data {
					case "p", "h2", "h3", "h4", "li", "blockquote", "pre":
						if t := strings.TrimSpace(nodeText(c)); t != "" {
							parts = append(parts, t)
						}
						return
					}
				}
				for child := c.FirstChild; child != nil; child = child.NextSibling {
					collect(child)
				}
			}
			collect(n)
			if text := strings.Join(parts, "\n\n"); text != "" && (priority > bestPriority || priority == bestPriority && runeLen(text) > runeLen(best)) {
				best, bestPriority = text, priority
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			visit(c)
		}
	}
	visit(doc)
	return best
}

// articleMainText — листовые блоки текста по порядку; соседние (разрыв до articleGapChars) — группа; берётся самая длинная.
func articleMainText(page string) string {
	z := xhtml.NewTokenizer(strings.NewReader(page))
	type open struct {
		tag      string
		start    int
		keep     bool
		hasChild bool
		text     strings.Builder
	}
	var stack []*open
	skip := 0
	offset := 0
	var groups [][]string
	var group []string
	lastEnd := -1
	for {
		tt := z.Next()
		raw := len(z.Raw())
		start := offset
		offset += raw
		if tt == xhtml.ErrorToken {
			break
		}
		switch tt {
		case xhtml.StartTagToken, xhtml.SelfClosingTagToken:
			name, hasAttr := z.TagName()
			tag := string(name)
			if articleStripTags[tag] && tt == xhtml.StartTagToken {
				skip++
				continue
			}
			if tag == "br" && len(stack) > 0 && skip == 0 {
				stack[len(stack)-1].text.WriteString("\n")
			}
			if (tag == "p" || tag == "div") && tt == xhtml.StartTagToken {
				class := ""
				for hasAttr {
					var k, v []byte
					k, v, hasAttr = z.TagAttr()
					if string(k) == "class" {
						class = string(v)
					}
				}
				for _, o := range stack {
					o.hasChild = true
				}
				stack = append(stack, &open{tag: tag, start: start, keep: tag == "p" || blockClassRe.MatchString(class)})
			}
		case xhtml.EndTagToken:
			name, _ := z.TagName()
			tag := string(name)
			if articleStripTags[tag] && skip > 0 {
				skip--
				continue
			}
			if (tag == "p" || tag == "div") && len(stack) > 0 {
				o := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				if !o.keep || o.hasChild {
					continue
				}
				t := strings.TrimSpace(articleSpaceRe.ReplaceAllString(o.text.String(), " "))
				if runeLen(t) < 40 {
					continue
				}
				if len(group) > 0 && o.start-lastEnd > articleGapChars {
					groups = append(groups, group)
					group = nil
				}
				group = append(group, t)
				lastEnd = offset
			}
		case xhtml.TextToken:
			if skip == 0 && len(stack) > 0 {
				stack[len(stack)-1].text.WriteString(html.UnescapeString(string(z.Text())))
			}
		}
	}
	if len(group) > 0 {
		groups = append(groups, group)
	}
	var best []string
	bestLen := 0
	for _, g := range groups {
		n := 0
		for _, t := range g {
			n += runeLen(t)
		}
		if n > bestLen {
			best, bestLen = g, n
		}
	}
	return strings.Join(best, "\n\n")
}

var ldJSONRe = regexp.MustCompile(`(?is)<script[^>]+application/ld\+json[^>]*>(.*?)</script>`)

func articleJSONLD(page string) (headline, body, image string) {
	for _, m := range ldJSONRe.FindAllStringSubmatch(page, -1) {
		var data any
		if json.Unmarshal([]byte(strings.TrimSpace(m[1])), &data) != nil {
			continue
		}
		nodes := []any{data}
		if dm, ok := data.(jx.M); ok && dm["@graph"] != nil {
			nodes = jx.List(dm, "@graph")
		} else if dl, ok := data.([]any); ok {
			nodes = dl
		}
		for _, n := range nodes {
			node, ok := n.(jx.M)
			if !ok {
				continue
			}
			types := jx.ToStrs(node["@type"])
			if s, ok := node["@type"].(string); ok {
				types = []string{s}
			}
			isArticle := false
			for _, t := range types {
				if t == "Article" || t == "NewsArticle" || t == "BlogPosting" || t == "ReportageNewsArticle" {
					isArticle = true
				}
			}
			if !isArticle {
				continue
			}
			img := ""
			switch v := node["image"].(type) {
			case string:
				img = v
			case []any:
				if len(v) > 0 {
					if s, ok := v[0].(string); ok {
						img = s
					} else if mm, ok := v[0].(jx.M); ok {
						img = jx.Str(mm, "url")
					}
				}
			case jx.M:
				img = jx.Str(v, "url")
			}
			if !strings.HasPrefix(img, "https://") || ArticleImageIsStub(img) {
				img = ""
			}
			text := func(v any) string {
				if l, ok := v.([]any); ok {
					var parts []string
					for _, x := range l {
						if s, ok := x.(string); ok {
							parts = append(parts, s)
						}
					}
					return strings.Join(parts, "\n")
				}
				s, _ := v.(string)
				return s
			}
			return strings.TrimSpace(text(node["headline"])), strings.TrimSpace(html.UnescapeString(tagRe.ReplaceAllString(text(node["articleBody"]), ""))), img
		}
	}
	return "", "", ""
}

var endsSentenceRe = regexp.MustCompile(`[.!?…]$`)

// ArticleIsKeywordList — SEO-список через запятую, а не предложение (og:description vc.ru).
func ArticleIsKeywordList(text string) bool {
	text = strings.TrimSpace(text)
	if text == "" || endsSentenceRe.MatchString(text) {
		return false
	}
	var parts []string
	for _, p := range strings.Split(text, ",") {
		if p = strings.TrimSpace(p); p != "" {
			parts = append(parts, p)
		}
	}
	if len(parts) < 4 {
		return false
	}
	words := 0
	for _, p := range parts {
		words += len(strings.Fields(p))
	}
	return float64(words)/float64(len(parts)) < 6
}

type articleData struct {
	Image       string `json:"image"`
	Description string `json:"description"`
	Published   int64  `json:"published"`
	ArticleText string `json:"article_text"`
	SourceURL   string `json:"source_url,omitempty"`
}

func articleParse(page string) articleData {
	_, body, ldImage := articleJSONLD(page)
	body = articleCleanPromotions(body)
	text := articleCleanPromotions(articleSemanticText(page))
	if text == "" {
		text = articleCleanPromotions(articleMainText(page))
	}
	if runeLen(body) > runeLen(text) {
		text = body
	}
	img := articleImage(page)
	if img == "" {
		img = ldImage
	}
	desc := articleMeta(page, "og:description")
	if desc == "" {
		desc = articleMeta(page, "description")
	}
	if articleRestricted(page) || articleIncomplete(text) {
		text = ""
	}
	return articleData{Image: img, Description: trimRunes(desc, 1000), Published: articlePublished(page), ArticleText: text}
}

func articleDecode(data []byte, contentType string) string {
	if decoded, err := charset.NewReader(bytes.NewReader(data), contentType); err == nil {
		if utf8, err := io.ReadAll(decoded); err == nil {
			return string(utf8)
		}
	}
	return string(data)
}

func articleBodyText(blocks []jx.M) string {
	var parts []string
	for _, b := range blocks {
		switch jx.Str(b, "type") {
		case "list":
			var items []string
			for _, it := range jx.Maps(b, "items") {
				items = append(items, jx.Str(it, "text"))
			}
			parts = append(parts, strings.Join(items, "\n"))
		case "p", "h", "quote":
			parts = append(parts, jx.Str(b, "text"))
		}
	}
	return strings.TrimSpace(strings.Join(parts, "\n\n"))
}

var articleParagraphRe = regexp.MustCompile(`\n{2,}`)

func articlePlainBlocks(text string) []jx.M {
	out := []jx.M{}
	for _, p := range articleParagraphRe.Split(text, -1) {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, jx.M{"type": "p", "text": p, "links": []any{}})
		}
	}
	return out
}
