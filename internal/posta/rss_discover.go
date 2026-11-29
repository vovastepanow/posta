package posta

import (
	"net/url"
	"regexp"
	"strings"
	"time"

	"posta/internal/jx"
)

var linkTagRe = regexp.MustCompile(`(?i)<link\b[^>]*>`)

var (
	rssAlternateRelRe   = regexp.MustCompile(`(?i)\balternate\b`)
	rssAlternateTypeRe  = regexp.MustCompile(`(?i)^application/((rss|atom)\+xml|feed\+json)(\s*;|$)`)
	rssBlueskyProfileRe  = regexp.MustCompile(`^(?:did:plc:[a-z2-7]{24}|[a-zA-Z0-9.-]{3,253})$`)
	linkAttrPatterns    = map[string]*regexp.Regexp{
		"rel":  linkAttrPattern("rel"),
		"type": linkAttrPattern("type"),
		"href": linkAttrPattern("href"),
	}
)

func linkAttrPattern(name string) *regexp.Regexp {
	return regexp.MustCompile(`(?i)\b` + name + `\s*=\s*(?:"([^"]*)"|'([^']*)')`)
}

func attrOf(tag, name string) string {
	re := linkAttrPatterns[name]
	if re == nil {
		re = linkAttrPattern(name)
	}
	m := re.FindStringSubmatch(tag)
	if m == nil {
		return ""
	}
	if m[1] != "" {
		return htmlAttr(m[1])
	}
	return htmlAttr(m[2])
}

// RSSDiscover — адрес ленты по адресу сайта: сам адрес или <link rel="alternate">.
func (a *App) RSSDiscover(raw string) (string, error) {
	return rssDiscover(raw, a.RSSGet)
}

func (u *U) RSSDiscover(raw string) (string, error) {
	return rssDiscover(raw, u.RSSGet)
}

func rssDiscover(raw string, fetch func(string, int64, time.Duration, string) FetchResultURL) (string, error) {
	r := fetch(raw, 3<<20, 15*time.Second, HTTPUA)
	if !r.OK {
		msg := "Страница не загрузилась"
		if r.Error != "" {
			msg += ": " + r.Error
		}
		return "", Bad("%s", msg)
	}
	if rssIsFeed(rssLoad(r.Bytes)) {
		return r.URL, nil
	}
	for _, tag := range linkTagRe.FindAllString(string(r.Bytes), -1) {
		if !rssAlternateRelRe.MatchString(attrOf(tag, "rel")) || !rssAlternateTypeRe.MatchString(strings.TrimSpace(attrOf(tag, "type"))) {
			continue
		}
		if href := attrOf(tag, "href"); href != "" {
			abs := RSSAbsoluteURL(r.URL, href)
			if strings.HasPrefix(strings.ToLower(abs), "http://") {
				abs = "https://" + abs[7:]
			}
			return abs, nil
		}
	}
	return "", Bad("На этой странице нет RSS-ленты")
}

var (
	rutubeChannelPath = regexp.MustCompile(`^/(?:channel|video/person)/(\d{1,20})/?(?:videos/?)?$`)
	tumblrNameRe      = regexp.MustCompile(`^[a-z0-9-]{1,32}$`)
	pinUserRe         = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)
	pinBoardRe        = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,100}$`)
	ytChannelIDRe     = regexp.MustCompile(`^UC[A-Za-z0-9_-]{22}$`)
	ytFeedIDRe        = regexp.MustCompile(`channel_id=(UC[A-Za-z0-9_-]{22})`)
	ytPageIDRe        = regexp.MustCompile(`"channelId":"(UC[A-Za-z0-9_-]{22})"|youtube\.com/channel/(UC[A-Za-z0-9_-]{22})`)
	pinterestHostRe   = regexp.MustCompile(`(^|\.)pinterest\.(com|ru)$`)
)

func RutubeChannelID(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || !strings.EqualFold(u.Hostname(), "rutube.ru") || u.User != nil || u.Port() != "" {
		return ""
	}
	if m := rutubeChannelPath.FindStringSubmatch(u.Path); m != nil && m[1] != "0" {
		return m[1]
	}
	return ""
}

var pinterestReserved = []string{"pin", "search", "ideas", "today", "explore", "categories", "login", "settings", "business"}

// RSSKnownFeed — ссылка YouTube, Pinterest или Tumblr → адрес ленты; "" — обычный сайт.
func (a *App) RSSKnownFeed(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "", nil
	}
	host := strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
	if user := xProfileName(raw); user != "" {
		return "https://x.com/" + user, nil
	}
	if user := threadsProfileName(raw); user != "" {
		return "https://www.threads.net/@" + user, nil
	}
	if user := instagramProfileName(raw); user != "" {
		return "https://www.instagram.com/" + user + "/", nil
	}
	if id := facebookPageID(raw); id != "" {
		return "https://www.facebook.com/" + id, nil
	}
	if id := dzenChannelID(raw); id != "" {
		return "https://dzen.ru/id/" + id, nil
	}
	if guild, channel := discordSource(raw); guild != "" {
		return "https://discord.com/channels/" + guild + "/" + channel, nil
	}
	if community := redditSourceName(raw); community != "" {
		return "https://www.reddit.com/r/" + community + "/.rss", nil
	}
	var parts []string
	for _, s := range strings.Split(strings.Trim(u.Path, "/"), "/") {
		if s != "" {
			parts = append(parts, s)
		}
	}
	switch {
	case host == "pikabu.ru":
		if community := pikabuCommunityURL(raw); community != "" {
			return community, nil
		}
	case host == "rutube.ru":
		if id := RutubeChannelID(raw); id != "" {
			return "https://rutube.ru/channel/" + id + "/", nil
		}
		return "", Bad("Нужна ссылка на канал Rutube с числовым ID")
	case host == "bsky.app":
		if len(parts) < 2 || parts[0] != "profile" || (len(parts) > 2 && !(len(parts) == 3 && parts[2] == "rss")) || !rssBlueskyProfileRe.MatchString(parts[1]) {
			return "", Bad("Нужна ссылка на профиль Bluesky")
		}
		return "https://bsky.app/profile/" + parts[1] + "/rss", nil
	case host == "tumblr.com" || strings.HasSuffix(host, ".tumblr.com"):
		name := strings.TrimSuffix(host, ".tumblr.com")
		if host == "tumblr.com" {
			name = ""
			if len(parts) > 0 {
				name = parts[0]
			}
		}
		name = strings.ToLower(name)
		if !tumblrNameRe.MatchString(name) {
			return "", Bad("Нужна ссылка на блог Tumblr: адрес вида имя.tumblr.com")
		}
		return "https://" + name + ".tumblr.com/rss", nil
	case pinterestHostRe.MatchString(host):
		user, board := "", ""
		if len(parts) > 0 {
			user = parts[0]
		}
		if len(parts) > 1 {
			board = parts[1]
		}
		if !pinUserRe.MatchString(user) || contains(pinterestReserved, strings.ToLower(user)) {
			return "", Bad("Нужна ссылка на профиль или доску Pinterest")
		}
		if board == "" {
			return "https://www.pinterest.com/" + user + "/feed.rss", nil
		}
		if !pinBoardRe.MatchString(board) {
			return "", Bad("Нужна ссылка на профиль или доску Pinterest")
		}
		return "https://www.pinterest.com/" + user + "/" + board + ".rss", nil
	case host == "youtu.be" || host == "youtube.com" || strings.HasSuffix(host, ".youtube.com"):
		if host == "youtu.be" {
			parts = nil
		}
		return a.rssYouTubeFeed(raw, parts)
	}
	return "", nil
}

func (a *App) rssYouTubeFeed(raw string, parts []string) (string, error) {
	head := ""
	if len(parts) > 0 {
		head = strings.ToLower(parts[0])
	}
	shorts := len(parts) > 0 && strings.ToLower(parts[len(parts)-1]) == "shorts"
	if head == "channel" && len(parts) > 1 && ytChannelIDRe.MatchString(parts[1]) {
		if shorts {
			return RSSYouTubeShortsFeed(parts[1]), nil
		}
		return YouTubeChannelFeedURL(parts[1]), nil
	}
	if strings.HasPrefix(head, "@") || ((head == "c" || head == "user") && len(parts) > 1) {
		r := a.RSSGet(raw, 3<<20, 15*time.Second, HTTPUA)
		if !r.OK {
			return "", Bad("Страница YouTube не загрузилась")
		}
		m := ytPageIDRe.FindStringSubmatch(string(r.Bytes))
		if m == nil {
			return "", Bad("Не нашёл канал YouTube по этой ссылке")
		}
		cid := m[1]
		if cid == "" {
			cid = m[2]
		}
		if shorts {
			return RSSYouTubeShortsFeed(cid), nil
		}
		return YouTubeChannelFeedURL(cid), nil
	}
	return "", Bad("Нужна ссылка на канал YouTube")
}

func RSSYouTubeShortsFeed(cid string) string {
	return "https://www.youtube.com/feeds/videos.xml?playlist_id=UUSH" + cid[2:]
}

func YouTubeChannelFeedURL(cid string) string {
	return "https://www.youtube.com/feeds/videos.xml?channel_id=" + cid
}

// RSSFeedKind — YouTube, YouTube Shorts, Pinterest, Tumblr или RSS.
func RSSFeedKind(feedURL string) string {
	host := strings.ToLower(hostOf(feedURL))
	switch {
	case strings.Contains(feedURL, "playlist_id=UUSH"):
		return "YouTube Shorts"
	case host == "youtube.com" || strings.HasSuffix(host, ".youtube.com"):
		return "YouTube"
	case pinterestHostRe.MatchString(host):
		return "Pinterest"
	case strings.HasSuffix(host, ".tumblr.com"):
		return "Tumblr"
	}
	return "RSS"
}

// RSSPostURLTrusted — ссылка записи RSS-источника безопасна: https, хост совпадает с хостом ленты или их поддомены.
func RSSPostURLTrusted(item jx.M) bool {
	key, link := jx.Str(item, "source_key"), jx.Str(item, "source_url")
	if !strings.HasPrefix(key, "rss:") || !strings.HasPrefix(link, "https://") {
		return false
	}
	h := func(u string) string { return strings.TrimPrefix(strings.ToLower(hostOf(u)), "www.") }
	feed, post := h(key[4:]), h(link)
	return feed != "" && post != "" && (feed == post || strings.HasSuffix(feed, "."+post) || strings.HasSuffix(post, "."+feed))
}
