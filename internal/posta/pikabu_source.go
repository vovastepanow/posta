package posta

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/html"
	"golang.org/x/net/html/charset"
	"posta/internal/jx"
)

var pikabuCommunityPath = regexp.MustCompile(`^/community/([a-zA-Z0-9_]{2,80})/?$`)

func pikabuCommunityURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() != "pikabu.ru" || u.User != nil || u.Port() != "" {
		return ""
	}
	m := pikabuCommunityPath.FindStringSubmatch(u.Path)
	if m == nil {
		return ""
	}
	return "https://pikabu.ru/community/" + m[1]
}

func pikabuHTML(data []byte) (*html.Node, error) {
	r, err := charset.NewReader(bytes.NewReader(data), "text/html")
	if err != nil {
		return nil, err
	}
	return html.Parse(r)
}

func pikabuAttr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

func pikabuHasClass(n *html.Node, name string) bool {
	for _, v := range strings.Fields(pikabuAttr(n, "class")) {
		if v == name {
			return true
		}
	}
	return false
}

func pikabuWalk(n *html.Node, fn func(*html.Node)) {
	fn(n)
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		pikabuWalk(c, fn)
	}
}

func pikabuSearchCommunities(data []byte) ([]DiscoveryCandidate, error) {
	doc, err := pikabuHTML(data)
	if err != nil {
		return nil, err
	}
	var out []DiscoveryCandidate
	recognized := false
	pikabuWalk(doc, func(n *html.Node) {
		if n.Type != html.ElementNode || n.Data != "script" || pikabuAttr(n, "data-entry") != "search" || n.FirstChild == nil {
			return
		}
		var config struct {
			Found struct {
				Communities []struct {
					Name   string `json:"name"`
					Link   string `json:"link"`
					Locked *bool  `json:"is_locked"`
					NSFW   *bool  `json:"is_nsfw"`
				} `json:"communities"`
			} `json:"found"`
		}
		if json.Unmarshal([]byte(n.FirstChild.Data), &config) != nil || config.Found.Communities == nil {
			return
		}
		recognized = true
		for _, c := range config.Found.Communities {
			if c.Locked == nil || *c.Locked || c.NSFW == nil || *c.NSFW {
				continue
			}
			id := pikabuCommunityURL("https://pikabu.ru/community/" + c.Link)
			if id != "" {
				out = append(out, DiscoveryCandidate{Platform: PlatformRSS, ID: id, Info: jx.M{"title": c.Name}})
			}
		}
	})
	if !recognized {
		return nil, errors.New("unrecognized Pikabu search response")
	}
	return out, nil
}

func pikabuCommunityPosts(data []byte, source string, count int, withText bool) ([]jx.M, error) {
	doc, err := pikabuHTML(data)
	if err != nil {
		return nil, err
	}
	var out []jx.M
	pikabuWalk(doc, func(n *html.Node) {
		if len(out) >= count || n.Type != html.ElementNode || n.Data != "article" || !pikabuHasClass(n, "story") {
			return
		}
		var title, link, text string
		var media []jx.M
		seenMedia := map[string]bool{}
		var at int64
		pikabuWalk(n, func(x *html.Node) {
			if x.Type != html.ElementNode {
				return
			}
			if x.Data == "a" && pikabuHasClass(x, "story__title-link") {
				link = RSSAbsoluteURL(source, pikabuAttr(x, "href"))
				var parts []string
				pikabuWalk(x, func(y *html.Node) {
					if y.Type == html.TextNode {
						parts = append(parts, y.Data)
					}
				})
				title = strings.TrimSpace(strings.Join(parts, " "))
			}
			if at == 0 {
				if v, err := strconv.ParseInt(pikabuAttr(x, "data-timestamp"), 10, 64); err == nil && v > 0 {
					at = v
				}
				if v, err := time.Parse(time.RFC3339, pikabuAttr(x, "datetime")); err == nil {
					at = v.Unix()
				}
			}
			inContent := false
			for parent := x; parent != nil && parent != n; parent = parent.Parent {
				if pikabuHasClass(parent, "story-block_type_image") || pikabuHasClass(parent, "story__content-inner") {
					inContent = true
					break
				}
			}
			if inContent {
				keys := []string{}
				if x.Data == "img" {
					keys = []string{"data-large-image", "data-src", "src"}
				}
				if x.Data == "video" || x.Data == "source" {
					keys = []string{"src", "data-src"}
				}
				for _, key := range keys {
					v := pikabuAttr(x, key)
					if !strings.HasPrefix(v, "https://") || seenMedia[v] {
						continue
					}
					seenMedia[v] = true
					if x.Data == "img" {
						media = append(media, jx.M{"image": v})
					} else {
						media = append(media, jx.M{"video": v})
					}
					break
				}
			}
			if pikabuHasClass(x, "story-block_type_text") {
				text += " " + strings.TrimSpace(nodeText(x))
			}
		})
		p, err := url.Parse(link)
		if err != nil || p.Scheme != "https" || p.Hostname() != "pikabu.ru" || !strings.HasPrefix(p.Path, "/story/") || title == "" {
			return
		}
		text = strings.TrimSpace(title + " " + text)
		if len(media) == 0 && (!withText || runeLen(text) < 120) {
			return
		}
		post := searchPost("Пикабу", "pikabu:"+source, source, title, text, "", "", link, at)
		if len(media) > 0 {
			setPostMedia(post, media)
			post["text_post"] = false
		}
		out = append(out, post)
	})
	return out, nil
}

func nodeText(n *html.Node) string {
	var parts []string
	pikabuWalk(n, func(x *html.Node) {
		if x.Type == html.TextNode {
			parts = append(parts, x.Data)
		}
	})
	return strings.Join(parts, " ")
}

// Read the site's own community directory before relying on web indexes.
func autopilotFindPikabuWith(query string, fetch func(string, int64, time.Duration, string) FetchResultURL) ([]DiscoveryCandidate, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, nil
	}
	raw := "https://pikabu.ru/search?q=" + url.QueryEscape(query)
	r := fetch(raw, 4<<20, 15*time.Second, BrowserUA)
	final, err := url.Parse(r.URL)
	if !r.OK || r.Status == 206 || err != nil || final.Scheme != "https" || final.Host != "pikabu.ru" ||
		final.User != nil || final.Fragment != "" || final.Path != "/search" || final.Query().Get("q") != query {
		return nil, errors.New("Pikabu public search unavailable")
	}
	found, err := pikabuSearchCommunities(r.Bytes)
	if err != nil {
		return nil, err
	}
	var out []DiscoveryCandidate
	seen := map[string]bool{}
	for _, c := range found {
		// The catalog still lowercases ordinary RSS identities. Do not
		// guess whether two differently cased Pikabu slugs are identical.
		id, ok := autopilotCandidateID(c)
		if !ok || seen[id] {
			continue
		}
		seen[id] = true
		c.Origin, c.OriginKind = fmt.Sprintf("поиск сообществ Пикабу «%s»", query), "other"
		out = append(out, c)
		if len(out) >= 8 {
			break
		}
	}
	return out, nil
}

func (u *U) discoveryFindPikabu(queries []string) []DiscoveryCandidate {
	if !u.TBool("search_pikabu") {
		return nil
	}
	var out []DiscoveryCandidate
	for _, q := range queries[:min(2, len(queries))] {
		found, err := autopilotFindPikabuWith(q, u.RSSGet)
		status := "empty"
		if err != nil {
			status = "unavailable"
			u.Log("-> Пикабу «%s»: %s", q, err)
		} else if len(found) > 0 {
			status = "ok"
		}
		if u.discoverySearchObservation != nil {
			u.discoverySearchObservation("pikabu", q, status)
		}
		out = append(out, found...)
	}
	return out
}
