package posta

import (
	"math"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	xhtml "golang.org/x/net/html"
	"posta/internal/jx"
)

// ---- Telegram: публичные страницы t.me/s/<канал> ----

// FetchTelegramChannelPage — страница канала (не чаще одного запроса к t.me в 1,5 с).
func (a *App) FetchTelegramChannelPage(channel string, before int64) string {
	if !IsValidTelegramChannel(channel) {
		return ""
	}
	HostThrottle("t.me", 1500*time.Millisecond)
	u := "https://t.me/s/" + url.PathEscape(channel)
	if before > 0 {
		u += "?before=" + strconv.FormatInt(before, 10)
	}
	b, _, _ := a.HTTPGetStatus(u, 12*time.Second, map[string]string{"User-Agent": "Mozilla/5.0 (compatible; Posta/1.0)"})
	return string(b)
}

type tgBlock struct{ Channel, ID, Content string }

// Read actual HTML attributes instead of matching data-post inside scripts,
// comments or arbitrary text. Service events delimit messages but are not
// publications and must not contribute to source activity or review samples.
func TelegramPageBlocks(page string) []tgBlock {
	type boundary struct {
		start, end  int
		channel, id string
		service     bool
	}
	var boundaries []boundary
	z := xhtml.NewTokenizer(strings.NewReader(page))
	offset := 0
	for {
		kind := z.Next()
		if kind == xhtml.ErrorToken {
			break
		}
		start := offset
		offset += len(z.Raw())
		if kind != xhtml.StartTagToken {
			continue
		}
		token := z.Token()
		if token.Data != "div" {
			continue
		}
		var post, classes string
		for _, attr := range token.Attr {
			switch attr.Key {
			case "data-post":
				post = attr.Val
			case "class":
				classes = attr.Val
			}
		}
		parts := strings.SplitN(post, "/", 2)
		if len(parts) != 2 || !dvachIDRe.MatchString(parts[1]) {
			continue
		}
		service := false
		for _, class := range strings.Fields(classes) {
			switch class {
			case "service_message", "tgme_widget_message_service", "tgme_widget_message_service_text":
				service = true
			}
		}
		boundaries = append(boundaries, boundary{start: start, end: offset, channel: parts[0], id: parts[1], service: service})
	}
	var out []tgBlock
	for i, b := range boundaries {
		if b.service {
			continue
		}
		end := len(page)
		if i+1 < len(boundaries) {
			end = boundaries[i+1].start
		}
		out = append(out, tgBlock{b.channel, b.id, page[b.end:end]})
	}
	return out
}

// The public widget does not expose downloadable equivalents of every
// attachment. Preserve the incomplete flag rather than pretending its
// visible caption is the entire original post.
func telegramUnsupportedWidget(content string) bool {
	z := xhtml.NewTokenizer(strings.NewReader(content))
	for {
		kind := z.Next()
		if kind == xhtml.ErrorToken {
			return false
		}
		if kind != xhtml.StartTagToken && kind != xhtml.SelfClosingTagToken {
			continue
		}
		token := z.Token()
		for _, attr := range token.Attr {
			if attr.Key != "class" {
				continue
			}
			for _, class := range strings.Fields(attr.Val) {
				switch class {
				case "tgme_widget_message_document_wrap", "tgme_widget_message_voice_player",
					"tgme_widget_message_audio_player", "tgme_widget_message_sticker",
					"tgme_widget_message_poll", "tgme_widget_message_location", "tgme_widget_message_contact":
					return true
				}
			}
		}
	}
}

var counterRe = regexp.MustCompile(`([\d.,]+)\s*([KkMm]?)`)

func TelegramParseCounter(text string) int64 {
	m := counterRe.FindStringSubmatch(strings.ReplaceAll(text, " ", ""))
	if m == nil {
		return 0
	}
	f, _ := strconv.ParseFloat(strings.ReplaceAll(m[1], ",", "."), 64)
	mult := map[string]float64{"k": 1000, "m": 1_000_000}[strings.ToLower(m[2])]
	if mult == 0 {
		mult = 1
	}
	return int64(math.Round(f * mult))
}

var timeRe = regexp.MustCompile(`(?i)<time[^>]*\sdatetime="([^"]+)"`)

func TelegramPostTime(content string) int64 {
	m := timeRe.FindStringSubmatch(content)
	if m == nil {
		return 0
	}
	t, err := time.Parse(time.RFC3339, htmlAttr(m[1]))
	if err != nil {
		return 0
	}
	return t.Unix()
}

var (
	reactionRe = regexp.MustCompile(`<i class="emoji"[^>]*><b>([^<]+)</b></i>([\d.,KkMm ]*)</span>`)
	viewsRe    = regexp.MustCompile(`tgme_widget_message_views">([^<]*)`)
)

type tgEngagement struct {
	Views     *int64
	Reactions map[string]int64
}

func TelegramPageEngagement(page string) (map[string]tgEngagement, []string) {
	return telegramPageEngagementBlocks(TelegramPageBlocks(page))
}

func telegramPageEngagementBlocks(blocks []tgBlock) (map[string]tgEngagement, []string) {
	out := map[string]tgEngagement{}
	var order []string
	for _, b := range blocks {
		r := map[string]int64{}
		for _, m := range reactionRe.FindAllStringSubmatch(b.Content, -1) {
			r[m[1]] += TelegramParseCounter(m[2])
		}
		e := tgEngagement{Reactions: r}
		if m := viewsRe.FindStringSubmatch(b.Content); m != nil {
			v := TelegramParseCounter(m[1])
			e.Views = &v
		}
		out[b.ID] = e
		order = append(order, b.ID)
	}
	return out, order
}

// telegramEngagementSnapshot — активность поста и медианы соседних постов канала.
func telegramEngagementSnapshot(page map[string]tgEngagement, postID string, postedAt int64) jx.M {
	p, ok := page[postID]
	if !ok || p.Views == nil {
		return nil
	}
	var views, rates []float64
	n := 0
	for id, o := range page {
		if id == postID || o.Views == nil {
			continue
		}
		n++
		views = append(views, float64(*o.Views))
		sum := int64(0)
		for _, v := range o.Reactions {
			sum += v
		}
		rates = append(rates, float64(sum)/math.Max(1, float64(*o.Views)))
	}
	var age any
	if postedAt > 0 {
		age = math.Round(float64(now()-postedAt)/360) / 10
	}
	snap := jx.M{"v": 1, "source": "telegram", "at": now(), "age_hours": age, "views": *p.Views, "reactions": p.Reactions, "neighbors": n,
		"neighbors_median_views": nil, "neighbors_median_reaction_rate": nil}
	if m := Median(views); m != nil {
		snap["neighbors_median_views"] = *m
	}
	if m := Median(rates); m != nil {
		snap["neighbors_median_reaction_rate"] = *m
	}
	return snap
}

var (
	tgMediaSplitRe = regexp.MustCompile(`<a class="tgme_widget_message_(?:photo_wrap|video_player|roundvideo_player)\b`)
	videoSrcRe     = regexp.MustCompile(`(?i)<video[^>]*?\ssrc="([^"]+)"`)
	videoPosterRe  = regexp.MustCompile(`(?i)<video[^>]*?\sposter="([^"]+)"`)
	bgImageRe      = regexp.MustCompile(`(?i)background-image:\s*url\(['"]?(https://[^'")\s]+)`)
	linkPreviewRe  = regexp.MustCompile(`(?is)tgme_widget_message_link_preview.*?background-image:\s*url\(['"]?(https://[^'")\s]+)`)
	videoPlayerRe  = regexp.MustCompile(`tgme_widget_message_(?:round)?video_player`)
)

func telegramHasClass(n *xhtml.Node, class string) bool {
	for _, c := range strings.Fields(telegramAttr(n, "class")) {
		if c == class {
			return true
		}
	}
	return false
}

func telegramAttr(n *xhtml.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

func telegramFindClass(n *xhtml.Node, class string) *xhtml.Node {
	if n.Type == xhtml.ElementNode && telegramHasClass(n, class) {
		return n
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if found := telegramFindClass(c, class); found != nil {
			return found
		}
	}
	return nil
}

func telegramDirectChildClass(n *xhtml.Node, class string) *xhtml.Node {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == xhtml.ElementNode && telegramHasClass(c, class) {
			return c
		}
	}
	return nil
}

func telegramInnerHTML(n *xhtml.Node) string {
	var b strings.Builder
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		_ = xhtml.Render(&b, c)
	}
	return b.String()
}

var telegramBlankLinesRe = regexp.MustCompile(`\n{3,}`)

func telegramPlainText(n *xhtml.Node) string {
	var b strings.Builder
	var walk func(*xhtml.Node)
	walk = func(node *xhtml.Node) {
		if node.Type == xhtml.TextNode {
			b.WriteString(node.Data)
			return
		}
		if node.Type == xhtml.ElementNode && node.Data == "br" {
			b.WriteByte('\n')
			return
		}
		for c := node.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
		if node.Type == xhtml.ElementNode && (node.Data == "p" || node.Data == "div" || node.Data == "li") {
			b.WriteByte('\n')
		}
	}
	walk(n)
	lines := strings.Split(b.String(), "\n")
	for i := range lines {
		lines[i] = strings.TrimSpace(lines[i])
	}
	return strings.TrimSpace(telegramBlankLinesRe.ReplaceAllString(strings.Join(lines, "\n"), "\n\n"))
}

func telegramPostTextFields(content string) (text, markup, forwardedFrom, forwardedURL string) {
	doc, err := xhtml.Parse(strings.NewReader(content))
	if err != nil {
		return
	}
	root := telegramFindClass(doc, "tgme_widget_message_bubble")
	if root == nil {
		root = doc
	}
	node := telegramDirectChildClass(root, "tgme_widget_message_text")
	if node == nil {
		node = telegramFindClass(root, "tgme_widget_message_text")
	}
	if node != nil {
		markup = telegramInnerHTML(node)
		text = telegramPlainText(node)
	}
	if node := telegramFindClass(doc, "tgme_widget_message_forwarded_from_name"); node != nil {
		forwardedFrom = strings.TrimSpace(telegramPlainText(node))
		forwardedURL = telegramAttr(node, "href")
	}
	if forwardedFrom == "" {
		if node := telegramFindClass(doc, "tgme_widget_message_forwarded_from_author"); node != nil {
			forwardedFrom = strings.TrimSpace(telegramPlainText(node))
		}
	}
	return
}

// TelegramPostMedia — медиа сообщения по плиткам альбома (старый
// интерфейс для счётчиков и истории). The complete inventory also includes
// unresolved tiles with their individual message links.
func TelegramPostMedia(content string, maxN int) []jx.M {
	var media []jx.M
	for _, tile := range telegramMediaInventory(content, maxN, "") {
		if jx.Str(tile, "image") != "" || jx.Str(tile, "video") != "" {
			media = append(media, jx.M{"image": jx.Str(tile, "image"), "video": jx.Str(tile, "video")})
		}
	}
	return media
}

func telegramMediaInventory(content string, maxN int, channel string) []jx.M {
	if maxN <= 0 {
		return nil
	}
	locs := tgMediaSplitRe.FindAllStringIndex(content, -1)
	var media []jx.M
	for i, l := range locs {
		end := len(content)
		if i+1 < len(locs) {
			end = locs[i+1][0]
		}
		part := content[l[0]:end]
		if e := strings.Index(part, "</a>"); e >= 0 {
			part = part[:e]
		}
		video := ""
		if m := videoSrcRe.FindStringSubmatch(part); m != nil {
			video = htmlAttr(m[1])
		}
		img := ""
		if m := videoPosterRe.FindStringSubmatch(part); m != nil {
			img = htmlAttr(m[1])
		} else if m := bgImageRe.FindStringSubmatch(part); m != nil {
			img = htmlAttr(m[1])
		}
		kind := "photo"
		if videoPlayerRe.MatchString(content[l[0]:l[1]]) {
			kind = "video"
		}
		tile := jx.M{"kind": kind, "image": img, "video": video}
		// Grouped tiles use distinct /messageID?single links. Never use the
		// album's outer ID to download the second or later video.
		if open := strings.IndexByte(part, '>'); open >= 0 && channel != "" {
			if link, err := url.Parse(attrOf(part[:open], "href")); err == nil && link.Scheme == "https" && link.Hostname() == "t.me" && link.User == nil && link.Port() == "" && link.Fragment == "" {
				pieces := strings.Split(strings.Trim(link.Path, "/"), "/")
				if len(pieces) == 2 && strings.EqualFold(pieces[0], channel) {
					link.RawQuery, link.ForceQuery = "", false
					if VideoPageVia(link.String()) == "tgu" {
						tile["url"] = link.String()
						if kind == "video" {
							tile["video_page"], tile["video_via"] = link.String(), "tgu"
						}
					}
				}
			}
		}
		media = append(media, tile)
		if len(media) >= maxN {
			break
		}
	}
	return media
}

// TelegramPostsFromHTML — посты с медиа (и текстовые, если withText) со страницы канала, свежие первыми.
func TelegramPostsFromHTML(page string, src jx.M, count int, withText bool, minText int) []jx.M {
	channel := strings.TrimLeft(jx.Str(src, "id"), "@")
	channelTitle := ""
	if m := channelTitleRe.FindStringSubmatch(page); m != nil {
		channelTitle = CleanHTMLText(m[1])
	}
	// A public channel page may include other embedded posts. Never
	// attribute a foreign data-post identifier to the requested channel.
	blocks := TelegramPageBlocks(page)
	own := blocks[:0]
	for _, b := range blocks {
		if strings.EqualFold(b.Channel, channel) {
			own = append(own, b)
		}
	}
	blocks = own
	eng, _ := telegramPageEngagementBlocks(blocks)
	posts := []jx.M{}
	for i := len(blocks) - 1; i >= 0 && len(posts) < count; i-- {
		b := blocks[i]
		text, textHTML, forwardedFrom, forwardedURL := telegramPostTextFields(b.Content)
		inventory := telegramMediaInventory(b.Content, 10, channel)
		inventoryIncomplete := telegramUnsupportedWidget(b.Content) || len(tgMediaSplitRe.FindAllStringIndex(b.Content, 11)) > 10
		var media []jx.M
		var imgs []string
		for _, m := range inventory {
			img, video := jx.Str(m, "image"), jx.Str(m, "video")
			if img != "" || video != "" {
				media = append(media, jx.M{"image": img, "video": video})
			}
			imgs = append(imgs, img)
		}
		images := MediaDedupeURLs(imgs)
		video := ""
		if len(media) > 0 {
			video = jx.Str(media[0], "video")
		}
		// Count missing video tiles independently of the playable ones.
		// Otherwise a mixed album is incorrectly declared complete.
		videoTiles, playableVideos := 0, 0
		missingPhoto := false
		for _, m := range inventory {
			if jx.Str(m, "kind") == "video" {
				videoTiles++
				if jx.Str(m, "video") != "" {
					playableVideos++
				}
			} else if jx.Str(m, "image") == "" {
				missingPhoto = true
			}
		}
		hasVideo := playableVideos > 0
		unavailable := !hasVideo && videoTiles > 0
		mediaIncomplete := inventoryIncomplete || missingPhoto || (videoTiles > playableVideos && len(inventory) > 1)
		if videoTiles == 1 && len(inventory) == 1 && jx.Str(inventory[0], "video_page") == "" {
			inventory[0]["video_page"], inventory[0]["video_via"] = "https://t.me/"+channel+"/"+b.ID, "tgu"
		}
		textOnly := !inventoryIncomplete && len(inventory) == 0 && withText && runeLen(text) >= minText && text != ""
		if len(inventory) == 0 && !textOnly && !inventoryIncomplete {
			continue
		}
		t := TelegramPostTime(b.Content)
		gallery := []jx.M{}
		if len(media) > 1 {
			gallery = media
		}
		name := jx.Str(src, "name")
		if name == "" {
			name = SourceDisplayName(PlatformTelegram, channel)
		}
		text = CleanPostAttribution(text, jx.M{"source": name, "channel_title": channelTitle, "url": "https://t.me/" + channel + "/" + b.ID})
		if text == "" {
			text = EmptyPostText
		}
		main := ""
		if len(images) > 0 {
			main = images[0]
		}
		linkImage := ""
		if m := linkPreviewRe.FindStringSubmatch(b.Content); m != nil {
			linkImage = htmlAttr(m[1])
		}
		posts = append(posts, jx.M{"image": main, "images": images[:min(10, len(images))], "link_image": linkImage, "gallery": gallery, "video": video,
			"text": text, "text_html": textHTML, "forwarded": forwardedFrom != "", "forwarded_from": forwardedFrom, "forwarded_url": forwardedURL,
			"text_post": textOnly, "source": name, "source_url": "https://t.me/" + strings.ToLower(channel), "post_id": b.ID, "posted_at": t, "url": "https://t.me/" + url.PathEscape(channel) + "/" + b.ID,
			"video_unavailable": unavailable, "media_incomplete": mediaIncomplete, "attachment_inventory_incomplete": inventoryIncomplete, "source_attachments": inventory, "expected_video_count": videoTiles, "engagement": telegramEngagementSnapshot(eng, b.ID, t)})
	}
	return posts
}

var subscribersRe = regexp.MustCompile(`(?i)<span class="counter_value">([^<]+)</span>\s*<span class="counter_type">subscribers?</span>`)

type TelegramFacts struct {
	Subscribers int64
	PostTimes   []int64
	PostViews   []*int64 // от новых к старым
}

func TelegramPageFacts(page string) TelegramFacts {
	f := TelegramFacts{}
	if m := subscribersRe.FindStringSubmatch(page); m != nil {
		f.Subscribers = TelegramParseCounter(m[1])
	}
	for _, b := range TelegramPageBlocks(page) {
		if t := TelegramPostTime(b.Content); t > 0 {
			f.PostTimes = append(f.PostTimes, t)
		}
	}
	eng, order := TelegramPageEngagement(page)
	for i := len(order) - 1; i >= 0; i-- {
		f.PostViews = append(f.PostViews, eng[order[i]].Views)
	}
	return f
}

const telegramPageCacheSeconds = 600

// TelegramChannelPageCached — страница канала из кэша (10 минут, в памяти) или из сети.
func (a *App) TelegramChannelPageCached(channel string, before int64) string {
	key := "tgpage:" + strings.ToLower(channel) + "|" + strconv.FormatInt(before, 10)
	if s, ok := Mem[string](a.Mem, key); ok {
		return s
	}
	page := a.FetchTelegramChannelPage(channel, before)
	if page != "" {
		a.Mem.Set(key, page, telegramPageCacheSeconds*time.Second)
	}
	return page
}

var (
	channelTitleRe = regexp.MustCompile(`(?is)class="tgme_channel_info_header_title"[^>]*>(.*?)</div>`)
	channelDescRe  = regexp.MustCompile(`(?is)class="tgme_channel_info_description"[^>]*>(.*?)</div>`)
	ogImageRe      = regexp.MustCompile(`<meta property="og:image" content="([^"]+)"`)
)

// TelegramChannelInfo — канал по странице t.me/s/; nil — канала нет или он закрыт.
func (a *App) TelegramChannelInfo(channel string, postCount int) jx.M {
	channel = strings.TrimLeft(strings.TrimSpace(channel), "@")
	page := a.TelegramChannelPageCached(channel, 0)
	if page == "" || !strings.Contains(page, `data-post="`) {
		return nil
	}
	title := ""
	if m := channelTitleRe.FindStringSubmatch(page); m != nil {
		title = CleanHTMLText(m[1])
	}
	desc := ""
	if m := channelDescRe.FindStringSubmatch(page); m != nil {
		desc = CleanHTMLText(m[1])
	}
	if title == "" {
		title = channel
	}
	f := TelegramPageFacts(page)
	return jx.M{"id": channel, "title": title, "description": trimRunes(desc, 500),
		"posts":       TelegramPostsFromHTML(page, jx.M{"id": channel, "name": SourceDisplayName(PlatformTelegram, title)}, postCount, false, 120),
		"linked":      TelegramLinkedChannels(page, channel),
		"subscribers": f.Subscribers, "post_times": f.PostTimes, "post_views": f.PostViews}
}

var tmeLinkRe = regexp.MustCompile(`https?://t\.me/(?:s/)?([A-Za-z][A-Za-z0-9_]{4,31})([/?"#'<\s]|$)`)

// TelegramLinkedChannels — каналы, на которые ссылаются посты.
func TelegramLinkedChannels(page, own string) []string {
	found := map[string]string{}
	var order []string
	for _, m := range tmeLinkRe.FindAllStringSubmatch(page, -1) {
		k := strings.ToLower(m[1])
		if k == strings.ToLower(own) || contains(telegramReservedPaths, k) || strings.HasSuffix(k, "bot") {
			continue
		}
		if _, ok := found[k]; !ok {
			order = append(order, k)
		}
		found[k] = m[1]
	}
	out := []string{}
	for _, k := range order {
		out = append(out, found[k])
	}
	return out
}
