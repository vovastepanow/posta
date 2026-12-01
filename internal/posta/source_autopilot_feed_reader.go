package posta

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"posta/internal/jx"
)

// One public publisher reader shared by discovery, source review and audits.
// Reading a feed does not grant source admission or start content analysis.
func (u *U) readPublisherListing(feed string) FetchResultURL {
	if platform, id, _, ok := autopilotSourceParts(feed); ok {
		switch platform {
		case PlatformTelegram:
			return autopilotReadListing("https://t.me/s/"+id, BrowserUA, u.RSSGet)
		case PlatformVK:
			return autopilotReadListing("https://vk.com/"+id, BrowserUA, u.RSSGet)
		case PlatformOK:
			return autopilotReadListing(okGroupURL(id), BrowserUA, u.RSSGet)
		case PlatformTikTok:
			return u.autopilotTikTokListing(id)
		case PlatformRSS:
			feed = id
		}
	}
	if autopilotPublicRedditFeed(feed) {
		return u.RSSGet("https://www.reddit.com/r/"+redditSourceName(feed)+"/new.json?limit=25", rssMaxBytes, 15*time.Second, HTTPUA)
	}
	if _, ok := autopilotMastodonFeed(feed); ok {
		return u.autopilotMastodonListing(feed)
	}
	if host, id := osnovaTimelineSource(feed); host != "" {
		return u.RSSGet(osnovaTimelineURL(host, id), rssMaxBytes, 15*time.Second, HTTPUA)
	}
	if id := RutubeChannelID(feed); id != "" {
		return u.RSSGet("https://rutube.ru/api/video/person/"+id+"/?page=1&format=json", rssMaxBytes, 15*time.Second, HTTPUA)
	}
	if pikabuCommunityURL(feed) != "" {
		return u.RSSGet(feed, rssMaxBytes, 15*time.Second, BrowserUA)
	}
	return autopilotReadRSS(feed, u.RSSGet)
}

// A bounded larger response is useful only for a confirmed size failure.
// Do not repeat a rate-limited or restricted request with another identity.
func autopilotReadListing(raw string, ua string, fetch func(string, int64, time.Duration, string) FetchResultURL) FetchResultURL {
	r := fetch(raw, rssMaxBytes, 15*time.Second, ua)
	if r.TooBig && r.Status >= 200 && r.Status < 300 {
		return fetch(raw, 5<<20, 15*time.Second, ua)
	}
	return r
}

// General RSS/Atom sources may move their feed to a new same-origin URL.
// Follow only an explicit HTML alternate link from the publisher, never
// guessed paths or links to login/challenge pages or another publisher.
func autopilotRSSAlternate(r FetchResultURL) string {
	return autopilotRSSAlternateDocument(r, rssLoad(r.Bytes))
}

func autopilotRSSAlternateDocument(r FetchResultURL, doc *xnode) string {
	if !r.OK || rssIsFeed(doc) || len(r.Bytes) == 0 {
		return ""
	}
	base, err := url.Parse(r.URL)
	if err != nil || base.Scheme != "https" || base.User != nil || base.Port() != "" {
		return ""
	}
	for _, tag := range linkTagRe.FindAllString(string(r.Bytes), -1) {
		rel := strings.Fields(strings.ToLower(attrOf(tag, "rel")))
		typ := strings.ToLower(strings.TrimSpace(strings.Split(attrOf(tag, "type"), ";")[0]))
		if !contains(rel, "alternate") || (typ != "application/rss+xml" && typ != "application/atom+xml" && typ != "application/feed+json") {
			continue
		}
		raw := RSSAbsoluteURL(r.URL, attrOf(tag, "href"))
		p, err := url.Parse(raw)
		if err != nil || p.Scheme != "https" || !strings.EqualFold(p.Hostname(), base.Hostname()) || p.User != nil || p.Port() != "" || p.RawQuery != "" || p.Fragment != "" || raw == r.URL {
			continue
		}
		if sharedSourceEligible(PlatformRSS, jx.M{"id": raw}) {
			return raw
		}
	}
	return ""
}

func autopilotReadRSS(feed string, fetch func(string, int64, time.Duration, string) FetchResultURL) FetchResultURL {
	r, _ := autopilotReadRSSDocument(feed, fetch)
	return r
}

// Validate the transport identity independently of XML syntax. A redirect
// to a different publisher (or another YouTube channel) must not supply
// evidence for the originally nominated source. Ordinary same-host feed
// migrations and the www alias remain valid.
func autopilotRSSReadMatchesSource(feed, final string) bool {
	if canonical, ok := canonicalYouTubeFeed(feed); ok {
		resolved, ok := canonicalYouTubeFeed(final)
		return ok && canonical == resolved
	}
	original, err := url.Parse(feed)
	resolved, finalErr := url.Parse(final)
	if err != nil || finalErr != nil || original.Scheme != "https" || resolved.Scheme != "https" ||
		original.User != nil || resolved.User != nil || original.Port() != "" || resolved.Port() != "" ||
		original.Hostname() == "" || resolved.Hostname() == "" || resolved.Fragment != "" {
		return false
	}
	host := func(u *url.URL) string { return strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.") }
	if host(original) != host(resolved) {
		return false
	}
	// A category, federated community or social profile is not the whole
	// domain. Same-host redirects to another publisher are not migrations.
	path := strings.TrimSuffix(original.Path, "/")
	switch {
	case strings.HasPrefix(path, "/feeds/c/"),
		strings.HasPrefix(path, "/@"),
		host(original) == "bsky.app" && strings.HasPrefix(path, "/profile/"),
		host(original) == "habr.com" && strings.HasPrefix(path, "/ru/rss/hubs/"):
		return path == strings.TrimSuffix(resolved.Path, "/") && original.RawQuery == resolved.RawQuery
	}
	return true
}

// Return the validated document with the response so callers can reuse the
// parse tree rather than decoding the same feed again.
func autopilotReadRSSDocument(feed string, fetch func(string, int64, time.Duration, string) FetchResultURL) (FetchResultURL, *xnode) {
	r := autopilotReadListing(feed, HTTPUA, fetch)
	if !r.OK {
		return r, nil
	}
	if r.Status == http.StatusPartialContent || !autopilotRSSReadMatchesSource(feed, r.URL) {
		r.OK = false
		return r, nil
	}
	doc := rssLoad(r.Bytes)
	if canonical, youtube := canonicalYouTubeFeed(feed); youtube {
		if !autopilotYouTubeDocumentMatches(canonical, doc) {
			r.OK = false
			return r, nil
		}
		return r, doc
	}
	if alternate := autopilotRSSAlternateDocument(r, doc); alternate != "" {
		replacement := autopilotReadListing(alternate, HTTPUA, fetch)
		if replacement.OK && replacement.Status != http.StatusPartialContent && autopilotRSSReadMatchesSource(feed, replacement.URL) {
			if replacementDoc := rssLoad(replacement.Bytes); rssIsFeed(replacementDoc) {
				return replacement, replacementDoc
			}
		}
	}
	return r, doc
}

func autopilotFeedReadReason(r FetchResultURL) string {
	switch {
	case r.Status == http.StatusTooManyRequests:
		return "rate_limited"
	case r.Status == http.StatusUnauthorized || r.Status == http.StatusForbidden:
		return "feed_access_restricted"
	case r.Status == http.StatusNotFound || r.Status == http.StatusGone:
		return "source_not_found"
	case r.TooBig:
		return "feed_too_large"
	default:
		return "feed_unavailable"
	}
}

// Native listing endpoints can share a host while representing unrelated
// publishers. Require the exact requested community/channel and do not
// interpret a redirected search or error page as an empty publisher.
func autopilotNativeListingMatches(feed, final string) bool {
	u, err := url.Parse(final)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" || u.Fragment != "" {
		return false
	}
	if host, id := osnovaTimelineSource(feed); host != "" {
		finalHost, finalID := osnovaTimelineSource(final)
		q, err := url.ParseQuery(u.RawQuery)
		return err == nil && host == finalHost && id == finalID && len(q) == 2 &&
			len(q["sorting"]) == 1 && q.Get("sorting") == "new" &&
			(len(q["subsitesIds"]) == 1 || len(q["subsitesids"]) == 1)
	}
	if id := RutubeChannelID(feed); id != "" {
		q, err := url.ParseQuery(u.RawQuery)
		if err != nil || u.Host != "rutube.ru" || u.Path != "/api/video/person/"+id+"/" {
			return false
		}
		for key, values := range q {
			if len(values) != 1 || (key != "page" && key != "format") ||
				(key == "page" && values[0] != "1") || (key == "format" && values[0] != "json") {
				return false
			}
		}
		return true
	}
	if source := pikabuCommunityURL(feed); source != "" {
		return u.RawQuery == "" && pikabuCommunityURL(final) == source
	}
	return false
}

// A verified ordinary editorial feed is a publisher listing, not a search
// response. Preserve the exact nominated feed separately from source_url,
// which older collectors overwrite with the article URL. Do not assign this
// provenance to social profiles, aggregator posts on other domains, or
// raw RSSParse calls (which also parse search-engine result feeds).
func autopilotEditorialFeedIdentity(feed string, post jx.M) bool {
	if !jx.Bool(post, "article_source") || RSSFeedKind(feed) != "RSS" ||
		!sharedSourceEligible(PlatformRSS, jx.M{"id": feed}) {
		return false
	}
	u, err := url.Parse(feed)
	link, linkErr := url.Parse(jx.Str(post, "url"))
	if err != nil || linkErr != nil || u.RawQuery != "" || u.Port() != "" ||
		link.Scheme != "https" || link.User != nil || link.Port() != "" || link.RawQuery != "" || link.Fragment != "" ||
		link.Path == "" || link.Path == "/" || strings.HasPrefix(u.Path, "/@") ||
		strings.HasPrefix(u.Path, "/feeds/c/") || u.Hostname() == "bsky.app" ||
		osnovaFeedLikeHost(u.Hostname()) {
		return false
	}
	return editorialFeedArticleHostMatches(u, link)
}

// BBC publishes its RSS from a dedicated feed host. Recognize only the
// documented first-party article domains, not arbitrary bbc subdomains.
func editorialFeedArticleHostMatches(feed, link *url.URL) bool {
	if strings.EqualFold(strings.TrimPrefix(feed.Hostname(), "www."), strings.TrimPrefix(link.Hostname(), "www.")) {
		return true
	}
	if feed.Host != "feeds.bbci.co.uk" || (link.Host != "www.bbc.co.uk" && link.Host != "www.bbc.com") {
		return false
	}
	if feed.Path == "/sport/rss.xml" {
		return strings.HasPrefix(link.Path, "/sport/")
	}
	return strings.HasPrefix(feed.Path, "/news/") && (strings.HasPrefix(link.Path, "/news/") || strings.HasPrefix(link.Path, "/sport/"))
}

// Remove only observed publisher tracking arguments from an already verified
// feed response. Unknown parameters might identify a different article or
// carry credentials; in that case preserve the URL and withhold provenance.
func editorialFeedCanonicalLink(feed, raw string) string {
	f, err := url.Parse(feed)
	u, linkErr := url.Parse(raw)
	if err != nil || linkErr != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" || u.Fragment != "" ||
		u.RawQuery == "" || !editorialFeedArticleHostMatches(f, u) {
		return raw
	}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil || len(q) == 0 {
		return raw
	}
	for k, v := range q {
		if len(v) != 1 {
			return raw
		}
		switch f.Host {
		case "feeds.bbci.co.uk":
			if !(k == "at_medium" && v[0] == "RSS" || k == "at_campaign" && v[0] == "rss") {
				return raw
			}
		case "habr.com":
			if !(k == "utm_source" && v[0] == "habrahabr" || k == "utm_medium" && v[0] == "rss" ||
				k == "utm_campaign" && v[0] != "" && strings.Trim(v[0], "0123456789") == "") {
				return raw
			}
		case "vc.ru", "dtf.ru":
			if k != "from" || v[0] != "rss" {
				return raw
			}
		default:
			return raw
		}
	}
	u.RawQuery = ""
	u.ForceQuery = false
	return u.String()
}

// Local Lemmy community feeds identify the community in the channel link
// and in each item's category domain. Do not infer identity from the host
// alone, from description links, or from raw search/aggregation feeds.
func autopilotLemmyCommunity(feed string) string {
	u, err := url.Parse(feed)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil ||
		u.Port() != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawPath != "" {
		return ""
	}
	name, ok := strings.CutPrefix(u.Path, "/feeds/c/")
	if !ok || !strings.HasSuffix(name, ".xml") {
		return ""
	}
	name = strings.TrimSuffix(name, ".xml")
	if len(name) < 1 || len(name) > 64 {
		return ""
	}
	for _, c := range name {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_') {
			return ""
		}
	}
	return "https://" + u.Host + "/c/" + name
}

func autopilotLemmyPostURL(feed, raw string) bool {
	f, err := url.Parse(feed)
	u, linkErr := url.Parse(raw)
	if err != nil || linkErr != nil || u.Scheme != "https" || u.Host != f.Host ||
		u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawPath != "" {
		return false
	}
	id, ok := strings.CutPrefix(u.Path, "/post/")
	n, err := strconv.ParseUint(id, 10, 64)
	return ok && err == nil && n > 0 && strconv.FormatUint(n, 10) == id
}

func autopilotLemmyListingIdentity(feed string, post jx.M) bool {
	return jx.Str(post, "public_lemmy_listing") == feed &&
		autopilotLemmyCommunity(feed) != "" &&
		sharedSourceEligible(PlatformRSS, jx.M{"id": feed}) &&
		autopilotLemmyPostURL(feed, jx.Str(post, "url"))
}

// Only the verified fetched document may supply listing provenance.
// The local community actor, item category and permalink must agree;
// federated actor aliases and unsupported shapes remain unverified.
func markAutopilotLemmyListing(feed, final string, doc *xnode, posts []jx.M) {
	community := autopilotLemmyCommunity(feed)
	if community == "" || feed != final || doc == nil || doc.N != "rss" {
		return
	}
	source, ok := autopilotPublicRSSID(feed)
	if !ok || source != "rss:"+feed {
		return
	}
	channel := doc.kid("channel")
	if channel == nil || len(channel.kids("link")) != 1 ||
		strings.TrimSpace(channel.kid("link").text()) != community {
		return
	}
	verified := map[string]bool{}
	items := channel.kids("item")
	for _, item := range items[:min(len(items), rssMaxItems)] {
		raw := rssItemLink(item, feed)
		cats := item.kids("category")
		guid := item.kid("guid")
		valid := autopilotLemmyPostURL(feed, raw) && len(cats) == 1 && cats[0].A["domain"] == community &&
			len(item.kids("link")) == 1 && len(item.kids("guid")) == 1 && guid != nil &&
			!strings.EqualFold(strings.TrimSpace(guid.A["isPermaLink"]), "false") &&
			strings.TrimSpace(guid.text()) == raw
		if earlier, exists := verified[raw]; exists {
			valid = valid && earlier
		}
		verified[raw] = valid
	}
	for _, post := range posts {
		if verified[jx.Str(post, "url")] {
			post["public_lemmy_listing"] = feed
		}
	}
}

func osnovaFeedLikeHost(host string) bool {
	return host == "api.vc.ru" || host == "api.dtf.ru"
}

func markAutopilotEditorialListing(feed, final string, posts []jx.M) {
	if !autopilotRSSReadMatchesSource(feed, final) {
		return
	}
	source, ok := autopilotPublicRSSID(feed)
	if !ok {
		return
	}
	for _, post := range posts {
		original := jx.Str(post, "url")
		canonical := editorialFeedCanonicalLink(feed, original)
		candidate := jx.Copy(post)
		candidate["url"] = canonical
		if autopilotEditorialFeedIdentity(feed, candidate) {
			post["url"] = canonical
			post["public_rss_listing"] = strings.TrimPrefix(source, "rss:")
			if jx.Str(post, "source_url") == "" {
				post["source_url"] = jx.Str(post, "url")
			}
		}
	}
}

// Parse one listing independently of earlier sources. Keep an unrecognized
// format distinct from a recognized feed whose parser failed.
func autopilotParseReviewListing(platform, id, feed string, res FetchResultURL) ([]jx.M, string) {
	if res.Status == http.StatusPartialContent {
		return nil, "feed_unavailable"
	}
	var posts []jx.M
	var err error
	if platform == PlatformTikTok {
		err = json.Unmarshal(res.Bytes, &posts)
	} else if platform == PlatformTelegram || platform == PlatformVK || platform == PlatformOK {
		posts, err = autopilotPublicSocialPosts(platform, id, res)
	} else if autopilotPublicRedditFeed(feed) {
		posts, err = autopilotRedditListing(res.Bytes, feed, res.URL)
	} else if _, ok := autopilotMastodonFeed(feed); ok {
		posts, err = autopilotMastodonSafeStatuses(res.Bytes, feed)
	} else if host, timelineID := osnovaTimelineSource(feed); host != "" {
		if !autopilotNativeListingMatches(feed, res.URL) {
			return nil, "feed_identity_unverified"
		}
		posts, err = osnovaTimelinePosts(res.Bytes, host, timelineID)
	} else if channel := RutubeChannelID(feed); channel != "" {
		if !autopilotNativeListingMatches(feed, res.URL) {
			return nil, "feed_identity_unverified"
		}
		posts, err = autopilotRutubeChannelPosts(res.Bytes, channel)
	} else if source := pikabuCommunityURL(feed); source != "" {
		if !autopilotNativeListingMatches(feed, res.URL) {
			return nil, "feed_identity_unverified"
		}
		posts, err = pikabuCommunityPosts(res.Bytes, source, 20, true)
	} else {
		if !autopilotRSSReadMatchesSource(feed, res.URL) {
			return nil, "feed_identity_unverified"
		}
		doc := rssLoad(res.Bytes)
		if !rssIsFeed(doc) {
			return nil, "unrecognized_feed"
		}
		if canonical, youtube := canonicalYouTubeFeed(feed); youtube && !autopilotYouTubeDocumentMatches(canonical, doc) {
			return nil, "feed_identity_unverified"
		}
		posts, err = rssParseLoadedDocument(doc, 20, "", res.URL, true, true, 0)
		if err == nil {
			markAutopilotEditorialListing(feed, res.URL, posts)
			markAutopilotLemmyListing(feed, res.URL, doc, posts)
		}
	}
	if err != nil {
		return posts, "feed_parse_failed"
	}
	return posts, ""
}
