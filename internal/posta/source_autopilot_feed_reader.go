package posta

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"time"

	"posta/internal/jx"
)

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
	return host(original) == host(resolved)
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
		posts, err = osnovaTimelinePosts(res.Bytes, host, timelineID)
	} else if channel := RutubeChannelID(feed); channel != "" {
		posts, err = autopilotRutubeChannelPosts(res.Bytes, channel)
	} else if source := pikabuCommunityURL(feed); source != "" {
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
	}
	if err != nil {
		return posts, "feed_parse_failed"
	}
	return posts, ""
}
