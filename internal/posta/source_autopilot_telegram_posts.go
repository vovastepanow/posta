package posta

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"posta/internal/jx"
)

// These are retrieval operators, not post verdicts. Do not apply job-related
// negatives to arbitrary topics: vacancies may be exactly what was requested.
func autopilotRetrievalQuery(query, topic string) string {
	if !isSMMDiscoveryIntent(topic) {
		return query
	}
	if strings.IndexFunc(query, func(r rune) bool { return unicode.In(r, unicode.Cyrillic) }) >= 0 {
		return query + " -вакансия -резюме -зарплата -работодатель -ищу -ищем -требования -обязанности"
	}
	return query + " -hiring -vacancy -salary -resume -recruitment"
}

// Search snippets are deliberately kept separate from full post inputs. The
// worker must still read the public channel before it can spend AI on review.
func autopilotTelegramPostCandidates(data []byte, query string, at time.Time) ([]DiscoveryCandidate, error) {
	var envelope struct {
		JSONRPC string          `json:"jsonrpc"`
		Error   json.RawMessage `json:"error"`
		Result  struct {
			IsError    bool `json:"isError"`
			Structured struct {
				Query string `json:"query"`
				Posts []struct {
					ID    int64  `json:"id"`
					Date  string `json:"date"`
					Text  string `json:"text"`
					URL   string `json:"telegram_url"`
					Venue struct {
						Type     string `json:"type"`
						Username string `json:"username"`
						Title    string `json:"title"`
						About    string `json:"about"`
					} `json:"venue"`
				} `json:"posts"`
			} `json:"structuredContent"`
		} `json:"result"`
	}
	if err := json.Unmarshal(data, &envelope); err != nil {
		return nil, err
	}
	r := envelope.Result.Structured
	if envelope.JSONRPC != "2.0" || len(envelope.Error) > 0 && string(envelope.Error) != "null" ||
		envelope.Result.IsError || r.Posts == nil || r.Query != query {
		return nil, errors.New("unrecognized Telegram post search response")
	}
	type author struct {
		candidate    DiscoveryCandidate
		posts        int
		profileMatch bool
	}
	seen := map[string]bool{}
	byID := map[string]*author{}
	var authors []*author
	for _, post := range r.Posts[:min(20, len(r.Posts))] {
		if post.Venue.Type != "channel" || !IsValidTelegramChannel(post.Venue.Username) || post.ID <= 0 {
			continue
		}
		p, err := url.Parse(post.URL)
		if err != nil || p.Scheme != "https" || p.Host != "t.me" || p.User != nil || p.RawQuery != "" || p.Fragment != "" ||
			!strings.EqualFold(p.Path, "/"+post.Venue.Username+"/"+strconv.FormatInt(post.ID, 10)) {
			continue
		}
		stamp, err := time.Parse(time.RFC3339, post.Date)
		if err != nil {
			stamp, err = time.Parse("2006-01-02T15:04:05", post.Date)
		}
		if err != nil || stamp.After(at.Add(24*time.Hour)) || stamp.Before(at.Add(-31*24*time.Hour)) {
			continue
		}
		id := strings.ToLower(post.Venue.Username)
		key := id + ":" + strconv.FormatInt(post.ID, 10)
		if seen[key] {
			continue
		}
		seen[key] = true
		a := byID[id]
		if a == nil {
			a = &author{candidate: DiscoveryCandidate{Platform: PlatformTelegram, ID: id, OriginKind: "post_search",
				Origin: "поиск публикаций Telegram «" + query + "»",
				Info: jx.M{"title": trimRunes(post.Venue.Title, 120), "search_post_url": post.URL,
					"search_snippet": trimRunes(post.Text, 600)}}}
			byID[id] = a
			authors = append(authors, a)
		}
		a.posts++
		// Rank sustained publishers before incidental mentions. No lexical
		// match is required: the provider handles morphology and synonyms.
		base := strings.Split(query, " -")[0]
		a.profileMatch = a.profileMatch || discoveryQueryEvidenceMatch(base, post.Venue.Title+" "+post.Venue.About)
	}
	score := func(a *author) int {
		n := min(a.posts, 3) * 4
		if a.profileMatch {
			n++
		}
		return n
	}
	sort.SliceStable(authors, func(i, j int) bool { return score(authors[i]) > score(authors[j]) })
	out := make([]DiscoveryCandidate, 0, len(authors))
	for _, a := range authors {
		a.candidate.Info["search_matching_posts"] = a.posts
		out = append(out, a.candidate)
	}
	return out, nil
}

func (u *U) autopilotTelegramPostSearchRequest(query string) ([]DiscoveryCandidate, error) {
	req := jx.M{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": jx.M{
		"name": "search_posts", "arguments": jx.M{"query": query, "days": 30, "limit": 20},
	}}
	r, err := u.FetchPublic("https://chatcrawler.app/mcp", FetchOpts{
		Method: "POST", Body: string(jx.Marshal(req)), MaxBytes: 256 << 10, Timeout: 12 * time.Second,
		Headers: map[string]string{"Content-Type": "application/json", "Accept": "application/json, text/event-stream", "MCP-Protocol-Version": "2025-03-26"},
	})
	if err != nil {
		return nil, err
	}
	if !r.OK || r.Status == 206 {
		if r.Status == 429 && u.DB != nil {
			until := autopilotBraveRetryAt(time.Now(), r.RetryAfter)
			_ = u.KVSet(u.Ctx, "autopilot_telegram_posts_pause_until", until.Unix(), time.Until(until))
		}
		return nil, fmt.Errorf("Telegram post search HTTP %d", r.Status)
	}
	return autopilotTelegramPostCandidates(r.Bytes, query, time.Now())
}

func telegramPostSearchCacheKey(query string) string {
	return fmt.Sprintf("telegram_posts:v1:%x", sha256.Sum256([]byte(strings.ToLower(strings.Join(strings.Fields(query), " ")))))
}

func (u *U) autopilotTelegramPostSearch(query string) ([]DiscoveryCandidate, error) {
	job, ok := u.Ctx.Value(autopilotLeaseContextKey{}).(*autopilotJob)
	if !ok || !validAutopilotPublicJob(job) || u.DB == nil {
		return nil, errors.New("Telegram post search requires an active public worker")
	}
	query = autopilotRetrievalQuery(query, job.Topic)
	if strings.TrimSpace(query) == "" || utf8.RuneCountInString(query) > 200 {
		return nil, errors.New("invalid Telegram post search query")
	}
	key := telegramPostSearchCacheKey(query)
	var cached []DiscoveryCandidate
	if u.CacheGet(u.Ctx, key, &cached) {
		return cached, nil
	}
	at := time.Now().UTC()
	if KV(u.App, u.Ctx, "autopilot_telegram_posts_pause_until", int64(0)) > at.Unix() {
		return nil, errors.New("Telegram post search cooldown")
	}
	// This is an extra shared ceiling inside the worker's existing fetch
	// budgets. Identical intents reuse a result across topics and processes.
	id := fmt.Sprintf("telegram_posts:%s:%x", at.Format("2006-01-02"), sha256.Sum256([]byte(query)))
	if err := reserveAutopilotJobBudget(u.Ctx, u.DB, job, id, "server", "telegram_posts", at, 1, 24); err != nil {
		return nil, err
	}
	out, err := u.autopilotTelegramPostSearchRequest(query)
	if err != nil {
		return nil, err
	}
	u.CacheSet(u.Ctx, key, out, 24*time.Hour)
	return out, nil
}
