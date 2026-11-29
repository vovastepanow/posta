package posta

import (
	"crypto/sha1"
	"encoding/hex"
	"net/mail"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"

	"posta/internal/jx"
)

func rssHTTPS(raw, base string) string {
	u := htmlAttr(strings.TrimSpace(raw))
	if base != "" && u != "" {
		u = RSSAbsoluteURL(base, u)
	}
	if !strings.HasPrefix(u, "https://") || len(u) > 1000 {
		return ""
	}
	if p, err := url.Parse(u); err != nil || p.Hostname() == "" || p.User != nil || (p.Port() != "" && p.Port() != "443") {
		return ""
	}
	return u
}

func rssItemLink(item *xnode, base string) string {
	// Atom may list self, feed and media links before the HTML alternate.
	for _, l := range item.kids("link") {
		rel := strings.ToLower(strings.TrimSpace(l.A["rel"]))
		typ := strings.ToLower(strings.TrimSpace(strings.Split(l.A["type"], ";")[0]))
		if (rel != "" && rel != "alternate") || (typ != "" && typ != "text/html" && typ != "application/xhtml+xml") {
			continue
		}
		raw := strings.TrimSpace(l.T)
		if raw == "" {
			raw = strings.TrimSpace(l.A["href"])
		}
		if link := rssHTTPS(raw, base); link != "" {
			return link
		}
	}
	// RSS GUIDs are permalinks by default, unless explicitly marked otherwise.
	guid := item.kid("guid")
	if guid != nil && !strings.EqualFold(strings.TrimSpace(guid.A["isPermaLink"]), "false") {
		return rssHTTPS(guid.text(), "")
	}
	return ""
}

type rssFile struct {
	URL, Type, Medium, Poster string
	Enclosure bool
}

func rssItemMedia(item *xnode) []rssFile {
	var files []rssFile
	add := func(n *xnode, medium string) {
		u := n.A["url"]
		if u == "" {
			u = n.A["href"]
		}
		m := strings.ToLower(n.A["medium"])
		if m == "" {
			m = medium
		}
		if u == "" && m == "thumbnail" {
			return
		}
		poster := ""
		if thumb:=n.kid("media:thumbnail");thumb!=nil{poster=thumb.A["url"]}
		files = append(files, rssFile{URL:u, Type:strings.ToLower(n.A["type"]), Medium:m, Poster:poster, Enclosure:n.N=="enclosure" || n.N=="link"})
	}
	// Preserve source order instead of grouping attachments by XML tag.
	for _, n := range item.K {
		switch n.N {
		case "enclosure", "media:content":
			add(n, "")
		case "link":
			if strings.EqualFold(n.A["rel"], "enclosure") { add(n, "") }
		case "media:group":
			// media:group represents alternate encodings of one object.
			// Retain one supported rendition rather than duplicating it.
			if selected:=rssMediaGroupChoice(n);selected!=nil{
				before:=len(files)
				add(selected,"")
				if len(files)>before&&files[before].Poster==""{
					if thumb:=n.kid("media:thumbnail");thumb!=nil{files[before].Poster=thumb.A["url"]}
				}
			}
			for _,thumb:=range n.kids("media:thumbnail"){add(thumb,"thumbnail")}
		case "media:thumbnail": add(n, "thumbnail")
		}
	}
	return files
}

var badImageExtRe = regexp.MustCompile(`(?i)\.(tiff?|svg|heic|heif|avif|ico|psd)$`)
var imageExtRe = regexp.MustCompile(`(?i)\.(jpe?g|png|gif|webp)(\?|$)`)

func rssImageOK(raw string) bool {
	u, err := url.Parse(raw)
	return err != nil || !badImageExtRe.MatchString(u.Path)
}

func rssIsImage(f rssFile) bool {
	return strings.HasPrefix(f.Type, "image/") || f.Medium == "image" || ((f.Type == "" || f.Type == "application/octet-stream") && f.Medium == "" && imageExtRe.MatchString(f.URL))
}

var pinimgRe = regexp.MustCompile(`^https://i\.pinimg\.com/(?:136x136|236x|474x|564x)/`)

func rssUpgradeImageURL(u string) string {
	return pinimgRe.ReplaceAllString(u, "https://i.pinimg.com/736x/")
}

var imgSrcRe = regexp.MustCompile(`(?i)<img\b[^>]*?\ssrc\s*=\s*["']([^"']+)["']`)

func rssHTMLImage(h, base string) string {
	if m := imgSrcRe.FindStringSubmatch(h); m != nil {
		return rssHTTPS(m[1], base)
	}
	return ""
}

var timeLayouts = []string{time.RFC1123Z, time.RFC1123, time.RFC3339, time.RFC3339Nano, "2006-01-02T15:04:05Z0700", "2006-01-02 15:04:05", "2006-01-02",
	"Mon, 2 Jan 2006 15:04:05 -0700", "Mon, 2 Jan 2006 15:04:05 MST", "2 Jan 2006 15:04:05 -0700"}

// ParseFeedTime — дата из RSS/Atom (strtotime-подобно для частых форматов).
func ParseFeedTime(raw string) int64 {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0
	}
	if t, err := mail.ParseDate(raw); err == nil {
		return t.Unix()
	}
	for _, l := range timeLayouts {
		if t, err := time.Parse(l, raw); err == nil {
			return t.Unix()
		}
	}
	return 0
}

func rssItemTime(item *xnode) int64 {
	for _, tag := range []string{"pubDate", "published", "updated", "dc:date"} {
		if t := ParseFeedTime(item.kid(tag).text()); t > 0 {
			return t
		}
	}
	return 0
}

func rssItems(doc *xnode) []*xnode {
	if doc.N == "feed" {
		return doc.kids("entry")
	}
	if it := doc.kid("channel").kids("item"); len(it) > 0 {
		return it
	}
	return doc.kids("item")
}

var videoIDRe = regexp.MustCompile(`^[A-Za-z0-9_-]{11}$`)

// RSSParse — посты ленты, самые свежие первыми: с картинкой (у видео — постер); YouTube — с ссылкой на ролик.
func RSSParse(data []byte, count int, name, feedURL string, keepNoImage, withText bool, minText int) ([]jx.M, error) {
	return rssParseLoadedDocument(rssLoad(data), count, name, feedURL, keepNoImage, withText, minText)
}

// Reuse an already validated document rather than decoding the same feed twice.
func rssParseLoadedDocument(doc *xnode, count int, name, feedURL string, keepNoImage, withText bool, minText int) ([]jx.M, error) {
	if !rssIsFeed(doc) {
		return nil, Bad("Это не RSS, Atom или JSON Feed.")
	}
	src := name
	if src == "" {
		src = SourceDisplayName(PlatformRSS, hostOf(feedURL))
	}
	kind := RSSFeedKind(feedURL)
	youtube := kind == "YouTube" || kind == "YouTube Shorts"
	shortsFeed := strings.Contains(feedURL, "playlist_id=UUSH")
	feed, feedErr := url.Parse(feedURL)
	lemmyFeed := feedErr == nil && strings.HasPrefix(feed.Path, "/feeds/c/")
	items := rssItems(doc)
	if len(items) > rssMaxItems {
		items = items[:rssMaxItems]
	}
	posts := []jx.M{}
	for _, item := range items {
		link := rssItemLink(item, feedURL)
		base := link
		if base == "" {
			base = feedURL
		}
		var body []string
		// Prefer the actual published body (RSS content:encoded or Atom
		// content) over a description/summary, including for inline media.
		for _, tag := range []string{"content:encoded", "content", "description", "summary", "media:description"} {
			body = append(body, item.kid(tag).html())
		}
		// Every body is needed for the audiovisual inventory. Parse its
		// attachment HTML only once and reuse it for both fallback paths.
		inline := make([][]rssFile, len(body))
		for i, h := range body {
			inline[i] = rssHTMLAttachments(h)
		}
		files := rssItemMedia(item)
		explicit := false
		for _, f := range files { if f.Medium!="thumbnail" {explicit=true;break} }
		if !explicit {
			// Inline HTML is an alternate source only when the feed did
			// not supply explicit attachments.
			for _, attachments := range inline {
				if len(attachments)>0 { files=append(files,attachments...);break }
			}
		}
		// Explicit photos do not prove that inline audio is absent.
		// Keep any declared audio even if the body and enclosures overlap.
		for _, attachments := range inline {
			for _, f := range attachments {
				if rssIsAudio(f) || f.Medium == "video" || strings.HasPrefix(f.Type, "video/") {
					files = append(files, f)
				}
			}
		}
		files = rssGuardianRenditions(files, feedURL)
		audioURLs, audioDeclared := rssAudioInventory(files, base)
		imageFallback := ""
		// Lemmy RSS exposes the original as an enclosure and a resized copy as
		// media:content. They are alternative representations, not an album.
		if lemmyFeed {
			enclosures := item.kids("enclosure")
			media := item.kids("media:content")
			if len(enclosures) == 1 && len(media) == 1 && len(files) == 2 && rssIsImage(files[0]) && rssIsImage(files[1]) {
				original, e1 := url.Parse(files[0].URL)
				preview, e2 := url.Parse(files[1].URL)
				if e1 == nil && e2 == nil && original.Scheme == "https" && original.Host != "" && preview.Scheme == "https" && preview.Host == feed.Host && strings.HasPrefix(preview.Path, "/pictrs/image/") && rssHTMLImage(item.kid("description").html(), base) == files[0].URL {
					imageFallback = files[1].URL
					files = files[:1]
				}
			}
		}
		videoID := ""
		if youtube {
			videoID = strings.TrimSpace(item.kid("yt:videoId").text())
			if !videoIDRe.MatchString(videoID) {
				videoID = ""
			}
		}
		var images []string
		addImage := func(raw string) {
			if raw = rssUpgradeImageURL(rssHTTPS(raw, base)); raw != "" && rssImageOK(raw) && !contains(images, raw) {
				images = append(images, raw)
			}
		}
		for _, f := range files {
			if rssIsImage(f) && f.Medium != "thumbnail" && rssImageOK(f.URL) {
				addImage(f.URL)
			}
		}
		if len(images) == 0 {
			for _, f := range files {
				if f.Medium == "thumbnail" && rssImageOK(f.URL) {
					addImage(f.URL)
					if len(images) > 0 {
						break
					}
				}
			}
		}
		if len(images) == 0 {
			for _, attachments := range inline {
				for _, f := range attachments {
					if rssIsImage(f) {
						addImage(f.URL)
					}
				}
				if len(images) > 0 {
					break
				}
			}
		}
		if len(images) == 0 && videoID != "" {
			addImage("https://i.ytimg.com/vi/" + videoID + "/hqdefault.jpg")
		}
		img := ""
		if len(images) > 0 {
			img = images[0]
		}
		title := CleanHTMLText(item.kid("title").html())
		desc := ""
		fullBodySelected := false
		for i, h := range body {
			if h != "" {
				desc = rssBodyText(h)
				if desc != "" {
					fullBodySelected = i < 2
					break
				}
			}
		}
		text := title
		if desc != "" && desc != title {
			text = strings.TrimSpace(title + "\n" + desc)
		}
		text = strings.TrimSpace(text)
		media, video, incomplete := rssOrderedMedia(files, base, images)
		incomplete = incomplete || audioDeclared
		textOnly := img == "" && video == "" && !incomplete && withText && runeLen(text) >= minText
		if img == "" && video == "" && !incomplete && !keepNoImage && !textOnly {
			continue
		}
		short := videoID != "" && (shortsFeed || strings.Contains(link, "/shorts/"))
		if videoID != "" && !short {
			text = strings.TrimSpace(text + "\nhttps://www.youtube.com/watch?v=" + videoID)
		}
		img = rssUpgradeImageURL(img)
		guid := strings.TrimSpace(item.kid("guid").text())
		if guid == "" {
			guid = strings.TrimSpace(item.kid("id").text())
		}
		if guid == "" {
			guid = link
		}
		if guid == "" {
			guid = img
		}
		if guid == "" { guid = video }
		if guid == "" && len(audioURLs) > 0 { guid = audioURLs[0] }
		if guid == "" {
			if text == "" { continue }
			guid = feedURL + "\n" + text + "\n" + item.kid("pubDate").text() + item.kid("published").text()
		}
		h := sha1.Sum([]byte(guid))
		if text == "" {
			text = EmptyPostText
		}
		p := jx.M{"image": img, "images": images, "gallery": []any{}, "video": video, "text": text, "source": src, "post_id": hex.EncodeToString(h[:])[:12],
			"posted_at": rssItemTime(item), "url": link, "video_unavailable": false, "engagement": nil, "text_post": textOnly}
		if len(media)>0 && videoID=="" { setPostMedia(p,media) }
		if incomplete { p["media_incomplete"] = true }
		if audioDeclared {
			p["audios"] = audioURLs
			p["audio_declared"] = true
		}
		if item.A["json_feed"]=="true" {
			p["feed_format"]="json_feed"
			if author:=item.kid("author").text();author!="" {p["author_name"]=author}
		}
		if kind == "RSS" && video == "" && !incomplete && feedErr == nil && feed != nil && !strings.HasPrefix(feed.Path, "/feeds/c/") && !strings.HasPrefix(feed.Path, "/@") {
			p["article_source"] = true
			// Distinguish a substantive published body from a headline or
			// description; only the former can independently stand alone
			// when an optional cover image is not part of the text format.
			if fullBodySelected && runeLen(desc) >= 800 {
				p["rss_article_body"] = true
			}
		}
		if imageFallback != "" && img != "" {
			p["image_fallback"] = imageFallback
		}
		if videoID != "" {
			p["video_via"] = "ytdlp"
			if short {
				p["video_page"] = "https://www.youtube.com/shorts/" + videoID
			} else {
				p["video_page"] = "https://www.youtube.com/watch?v=" + videoID
			}
		}
		posts = append(posts, p)
	}
	sort.SliceStable(posts, func(i, j int) bool { return jx.Int(posts[i], "posted_at") > jx.Int(posts[j], "posted_at") })
	if len(posts) > count {
		posts = posts[:max(0, count)]
	}
	return posts, nil
}
