package posta

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"posta/internal/jx"
)

var redditSourcePath = regexp.MustCompile(`^/r/([A-Za-z0-9_]{3,21})(?:/|/\.rss)?package posta

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"posta/internal/jx"
)

)
var redditPostPath = regexp.MustCompile(`^/r/([A-Za-z0-9_]{3,21})/comments/[A-Za-z0-9]+(?:/[^/]+)?/?package posta

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"posta/internal/jx"
)

)

// A post permalink must identify the same subreddit, not just Reddit.
// Comment deep links, search pages and credentials are not post identities.
func redditPostMatchesCommunity(community, raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host != "www.reddit.com" ||
		u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	m := redditPostPath.FindStringSubmatch(u.Path)
	return m != nil && strings.EqualFold(m[1], community)
}

func redditSourceName(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || (u.Hostname() != "www.reddit.com" && u.Hostname() != "reddit.com") || u.User != nil || u.Port() != "" {
		return ""
	}
	if m := redditSourcePath.FindStringSubmatch(u.Path); m != nil {
		return strings.ToLower(m[1])
	}
	return ""
}

var redditTokens = struct {
	sync.Mutex
	tokens map[string]struct {
		token   string
		expires int64
	}
}{tokens: map[string]struct {
	token   string
	expires int64
}{}}

func (u *U) redditReadToken(ctx context.Context) (string, error) {
	key := u.NetworkAppKey("REDDIT_CLIENT_ID")
	if key == "" || u.NetworkAppKey("REDDIT_CLIENT_SECRET") == "" {
		return "", Bad("Для чтения Reddit нужны ключи приложения Reddit.")
	}
	redditTokens.Lock()
	defer redditTokens.Unlock()
	if entry := redditTokens.tokens[key]; entry.token != "" && entry.expires > time.Now().Unix()+60 {
		return entry.token, nil
	}
	t, err := u.tokenRequest(ctx, "https://www.reddit.com/api/v1/access_token", url.Values{"grant_type": {"client_credentials"}}, "REDDIT_CLIENT_ID", "REDDIT_CLIENT_SECRET", "Reddit не выдал токен для чтения", map[string]string{"User-Agent": redditUA})
	if err != nil {
		return "", err
	}
	expires, _ := strconv.ParseInt(t["expires_at"], 10, 64)
	if t["access_token"] == "" {
		return "", Bad("Reddit не выдал токен для чтения.")
	}
	redditTokens.tokens[key] = struct {
		token   string
		expires int64
	}{t["access_token"], expires}
	return t["access_token"], nil
}

func (u *U) redditRead(path string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(u.Ctx, 20*time.Second)
	defer cancel()
	token, err := u.redditReadToken(ctx)
	if err != nil {
		return nil, err
	}
	r, err := networkHTTP(ctx, "GET", "https://oauth.reddit.com"+path, map[string]string{"Authorization": "Bearer " + token, "User-Agent": redditUA}, nil)
	if err != nil {
		return nil, err
	}
	if r.Status != 200 {
		return nil, fmt.Errorf("Reddit API: ответ %d", r.Status)
	}
	return r.Raw, nil
}

func redditListingPosts(data []byte, community string, count int, withText bool) ([]jx.M, error) {
	var response struct {
		Data struct {
			Children []struct {
				Data struct {
					Title     string  `json:"title"`
					Selftext  string  `json:"selftext"`
					Permalink string  `json:"permalink"`
					Subreddit string  `json:"subreddit"`
					Created   float64 `json:"created_utc"`
					Over18    bool    `json:"over_18"`
					IsVideo   bool    `json:"is_video"`
					Removed   string  `json:"removed_by_category"`
					URL       string  `json:"url"`
					Media     struct {
						RedditVideo struct {
							FallbackURL string `json:"fallback_url"`
						} `json:"reddit_video"`
					} `json:"media"`
					SecureMedia struct {
						RedditVideo struct {
							FallbackURL string `json:"fallback_url"`
						} `json:"reddit_video"`
					} `json:"secure_media"`
					GalleryData struct {
						Items []struct {
							MediaID string `json:"media_id"`
						} `json:"items"`
					} `json:"gallery_data"`
					MediaMetadata map[string]struct {
						Status string `json:"status"`
						Source struct {
							URL string `json:"u"`
						} `json:"s"`
					} `json:"media_metadata"`
					Preview struct {
						Images []struct {
							Source struct {
								URL string `json:"url"`
							} `json:"source"`
						} `json:"images"`
					} `json:"preview"`
				} `json:"data"`
			} `json:"children"`
		} `json:"data"`
	}
	if err := json.Unmarshal(data, &response); err != nil {
		return nil, err
	}
	if response.Data.Children == nil {
		return nil, Bad("Reddit: отсутствует список публикаций в ответе API.")
	}
	if count <= 0 {
		return nil, nil
	}
	var out []jx.M
	for _, row := range response.Data.Children {
		p := row.Data
		link := "https://www.reddit.com" + p.Permalink
		if p.Removed != "" || !strings.EqualFold(p.Subreddit, community) ||
			!redditPostMatchesCommunity(community, link) || p.Title == "" {
			continue
		}
		var images []string
		for _, item := range p.GalleryData.Items {
			m := p.MediaMetadata[item.MediaID]
			if image := html.UnescapeString(m.Source.URL); m.Status == "valid" && strings.HasPrefix(image, "https://") {
				images = append(images, image)
			}
		}
		incomplete := len(p.GalleryData.Items) != len(images)
		if len(images) == 0 && len(p.Preview.Images) > 0 {
			images = append(images, html.UnescapeString(p.Preview.Images[0].Source.URL))
		}
		if len(images) == 0 && strings.HasPrefix(p.URL, "https://i.redd.it/") {
			images = append(images, p.URL)
		}
		text := strings.TrimSpace(p.Title + "\n" + p.Selftext)
		// Reddit's fallback MP4 can contain only the DASH video track.
		// Preserve it for playback, but it does not prove complete audio.
		// A declared video with missing URL must not become a photo/text post.
		incomplete = incomplete || p.IsVideo || p.SecureMedia.RedditVideo.FallbackURL != "" || p.Media.RedditVideo.FallbackURL != ""
		video := html.UnescapeString(p.SecureMedia.RedditVideo.FallbackURL)
		if video == "" {
			video = html.UnescapeString(p.Media.RedditVideo.FallbackURL)
		}
		if !strings.HasPrefix(video, "https://v.redd.it/") {
			video = ""
		}
		if !incomplete && len(images) == 0 && video == "" && (!withText || runeLen(text) < 120) {
			continue
		}
		post := searchPost("Reddit", "reddit:"+strings.ToLower(community), "https://www.reddit.com/r/"+community+"/.rss", p.Title, text, "", "", link, int64(p.Created))
		post["source_sensitive"] = p.Over18
		if len(images) > 0 {
			media := make([]jx.M, 0, len(images))
			for _, image := range images {
				media = append(media, jx.M{"image": image})
			}
			setPostMedia(post, media)
		}
		if video != "" {
			post["video"] = video
		}
		if incomplete {
			post["media_incomplete"] = true
		}
		if incomplete || len(images) > 0 || video != "" {
			post["text_post"] = false
		}
		out = append(out, post)
		if len(out) >= count {
			break
		}
	}
	return out, nil
}
