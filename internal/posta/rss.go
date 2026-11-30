package posta

import (
	"net/url"
	"strings"
	"time"

	"posta/internal/jx"
)

// RSS 2.0, RSS 1.0 и Atom: посты с картинками в том же виде, что у Telegram. Запросы — только через FetchPublic.

const (
	rssMaxBytes = 2 << 20
	rssMaxItems = 100
)

type FetchResultURL struct {
	FetchResult
	URL string
}

func hostOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return u.Hostname()
}

// RSSFetchPosts — свежие посты ленты по адресу (YouTube без ленты — через yt-dlp).
func rssNamedPosts(posts []jx.M, name string) []jx.M {
	if name != "" {
		for _, post := range posts {
			post["source"] = name
		}
	}
	return posts
}

func (u *U) RSSFetchPosts(feedURL string, count int, name string, keepNoImage, withText bool) ([]jx.M, error) {
	if count <= 0 {
		return nil, nil
	}
	if _, ok := autopilotMastodonFeed(feedURL); ok {
		r := u.autopilotMastodonListing(feedURL)
		if !r.OK {
			return nil, Bad("Mastodon: публичная лента недоступна: %s", fetchFailure(r.FetchResult))
		}
		posts, err := autopilotMastodonSafeStatuses(r.Bytes, feedURL)
		if err != nil {
			return nil, err
		}
		var out []jx.M
		for _, post := range posts {
			if !PostItemHasMedia(post) && !keepNoImage && (!withText || runeLen(strings.TrimSpace(jx.Str(post, "text"))) < 120) {
				continue
			}
			if name != "" {
				post["source"] = name
			}
			out = append(out, post)
			if len(out) >= count {
				break
			}
		}
		return out, nil
	}
	if id := dzenChannelID(feedURL); id != "" {
		r := u.RSSGet("https://dzen.ru/api/v3/launcher/more?channel_id="+id, rssMaxBytes, 15*time.Second, BrowserUA)
		if !r.OK {
			return nil, Bad("Дзен: канал не загрузился: %s", r.Error)
		}
		posts, err := dzenChannelPosts(r.Bytes, id, count, withText, time.Now())
		for _, p := range posts {
			if jx.Str(p, "video") == "" && jx.Str(p, "video_via") == "" && !jx.Bool(p, "video_unavailable") {
				p["article_source"] = true
			}
			if name != "" {
				p["source"] = name
			}
		}
		return posts, err
	}
	if username := instagramProfileName(feedURL); username != "" {
		posts, err := u.instagramReadProfile(username, count, withText)
		return rssNamedPosts(posts, name), err
	}
	if id := facebookPageID(feedURL); id != "" {
		posts, err := u.facebookReadPage(id, count, withText)
		return rssNamedPosts(posts, name), err
	}
	if username := threadsProfileName(feedURL); username != "" {
		body, err := u.threadsRead("profile_posts", url.Values{"username": {username}, "fields": {threadsProfileFields}})
		if err != nil {
			return nil, err
		}
		posts, err := threadsProfilePosts(body, username, count, withText)
		return rssNamedPosts(posts, name), err
	}
	if guild, channel := discordSource(feedURL); guild != "" {
		body, err := u.discordRead("/channels/" + channel + "/messages?limit=50")
		if err != nil {
			return nil, err
		}
		posts, err := discordMessages(body, guild, channel, count, withText)
		return rssNamedPosts(posts, name), err
	}
	if username := xProfileName(feedURL); username != "" {
		r := u.RSSGet("https://x.com/"+username, 4<<20, 15*time.Second, BrowserUA)
		if !r.OK {
			return nil, Bad("X: профиль не загрузился: %s", r.Error)
		}
		posts := xProfilePosts(r.Bytes, username, count, withText)
		if len(posts) == 0 {
			return nil, Bad("X: публичная лента недоступна или в ней нет подходящих постов.")
		}
		return rssNamedPosts(posts, name), nil
	}
	if community := redditSourceName(feedURL); community != "" && u.NetworkAppKey("REDDIT_CLIENT_ID") != "" && u.NetworkAppKey("REDDIT_CLIENT_SECRET") != "" {
		data, err := u.redditRead("/r/" + community + "/new?limit=50")
		if err != nil {
			return nil, err
		}
		posts, err := redditListingPosts(data, community, count, withText)
		return rssNamedPosts(posts, name), err
	}
	if source := pikabuCommunityURL(feedURL); source != "" {
		r := u.RSSGet(source, rssMaxBytes, 15*time.Second, BrowserUA)
		if !r.OK || r.Status == 206 || !autopilotNativeListingMatches(source, r.URL) {
			return nil, Bad("Пикабу: не подтверждён полный ответ сообщества (HTTP %d).", r.Status)
		}
		posts, err := pikabuCommunityPosts(r.Bytes, source, count, withText)
		for _, p := range posts {
			p["article_source"] = true
			if name != "" {
				p["source"] = name
			}
		}
		return posts, err
	}
	if host, id := osnovaTimelineSource(feedURL); host != "" {
		r := u.RSSGet(osnovaTimelineURL(host, id), rssMaxBytes, 15*time.Second, HTTPUA)
		if !r.OK || r.Status == 206 || !autopilotNativeListingMatches(feedURL, r.URL) {
			return nil, Bad("%s: не подтверждён полный ответ сообщества (HTTP %d).", host, r.Status)
		}
		posts, err := osnovaTimelinePosts(r.Bytes, host, id)
		if err != nil {
			return nil, err
		}
		var out []jx.M
		for _, p := range posts {
			if jx.Str(p, "image") == "" && !keepNoImage && !(withText && runeLen(jx.Str(p, "text")) >= 120) {
				continue
			}
			if name != "" {
				p["source"] = name
			}
			out = append(out, p)
			if len(out) >= count {
				break
			}
		}
		return out, nil
	}
	if id := RutubeChannelID(feedURL); id != "" {
		api := "https://rutube.ru/api/video/person/" + id + "/?page=1&format=json"
		r := u.RSSGet(api, rssMaxBytes, 15*time.Second, HTTPUA)
		if !r.OK || r.Status == 206 || !autopilotNativeListingMatches(feedURL, r.URL) {
			return nil, Bad("Rutube: не подтверждён полный ответ канала (HTTP %d).", r.Status)
		}
		posts, err := autopilotRutubeChannelPosts(r.Bytes,id)
		if err != nil {
			return nil, err
		}
		if len(posts) > count {
			posts = posts[:count]
		}
		return rssNamedPosts(posts, name), nil
	}
	// Reuse the existing validated same-origin alternate-feed resolver and
	// bounded size retry. No special API source is routed through this path.
	r, doc := autopilotReadRSSDocument(feedURL, u.RSSGet)
	if !r.OK || r.Status == 206 || !rssIsFeed(doc) {
		if cid, tab, ok := YouTubeFeedChannel(feedURL); ok && r.Status != 401 && r.Status != 403 && r.Status != 429 {
			u.Log("YouTube: лента недоступна (%d), список роликов взят через yt-dlp", r.Status)
			posts, err := u.YouTubeChannelPosts(cid, tab, count)
			if len(posts) > count {
				posts = posts[:count]
			}
			return posts, err
		}
		if r.OK {
			return nil, Bad("Лента: неполный ответ или неподдерживаемая XML-разметка (HTTP %d).", r.Status)
		}
		return nil, Bad("Лента не загрузилась: %s", fetchFailure(r.FetchResult))
	}
	posts, err := rssParseLoadedDocument(doc, count, name, r.URL, keepNoImage, withText, 120)
	if err == nil {
		markAutopilotEditorialListing(feedURL, r.URL, posts)
		markAutopilotLemmyListing(feedURL, r.URL, doc, posts)
	}
	return posts, err
}

// RSSFeedTitle — название ленты, иначе хост.
func (a *App) RSSFeedTitle(feedURL string) string {
	host := hostOf(feedURL)
	r := a.RSSGet(feedURL, rssMaxBytes, 15*time.Second, HTTPUA)
	title := ""
	if r.OK {
		if doc := rssLoad(r.Bytes); rssIsFeed(doc) {
			n := doc
			if doc.N != "feed" {
				n = doc.kid("channel")
			}
			title = CleanHTMLText(n.kid("title").html())
		}
	}
	if title == "" {
		title = host
	}
	return trimRunes(title, 120)
}
