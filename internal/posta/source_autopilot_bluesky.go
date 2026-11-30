package posta

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"posta/internal/jx"
)

var autopilotBlueskyRecordKey = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

// The DID is stable when an account changes its handle. Bind the record URI
// and the profile URL to the same DID before allowing source nomination.
func autopilotBlueskyProfileDID(raw string) string {
	p, err := url.Parse(raw)
	if err != nil || p.Scheme != "https" || p.Host != "bsky.app" || p.User != nil || p.RawQuery != "" || p.Fragment != "" {
		return ""
	}
	parts := strings.Split(strings.Trim(p.Path, "/"), "/")
	if len(parts) != 2 || parts[0] != "profile" || !blueskyDID.MatchString(parts[1]) {
		return ""
	}
	return parts[1]
}

// Match every original record blob to its ordered full-size public CDN view.
// Never use a thumbnail, quote, external card, or mismatched author/blob.
var autopilotBlueskyImageCID = regexp.MustCompile(`^b[a-z2-7]{20,100}$`)

func autopilotBlueskyImages(record, view json.RawMessage, did string) []string {
	var r struct {
		Type string `json:"$type"`
		Images []struct {
			Image struct {
				Type string `json:"$type"`
				Ref struct { Link string `json:"$link"` } `json:"ref"`
				Mime string `json:"mimeType"`
			} `json:"image"`
		} `json:"images"`
	}
	var v struct {
		Type string `json:"$type"`
		Images []struct { Fullsize string `json:"fullsize"` } `json:"images"`
	}
	if json.Unmarshal(record,&r)!=nil || json.Unmarshal(view,&v)!=nil ||
		r.Type!="app.bsky.embed.images" || v.Type!="app.bsky.embed.images#view" ||
		len(r.Images)==0 || len(r.Images)>4 || len(v.Images)!=len(r.Images) {return nil}
	var images []string
	seen:=map[string]bool{}
	for i, entry:=range r.Images {
		blob:=entry.Image
		if blob.Type!="blob" || !autopilotBlueskyImageCID.MatchString(blob.Ref.Link) ||
			(blob.Mime!="image/jpeg" && blob.Mime!="image/png") || seen[blob.Ref.Link] {return nil}
		raw:=v.Images[i].Fullsize
		p,err:=url.Parse(raw)
		if err!=nil || p.Scheme!="https" || p.Host!="cdn.bsky.app" || p.User!=nil || p.RawQuery!="" || p.Fragment!="" {return nil}
		prefix:="/img/feed_fullsize/plain/"+did+"/"+blob.Ref.Link
		if p.Path!=prefix+"@jpeg" && p.Path!=prefix+"@png" {return nil}
		seen[blob.Ref.Link]=true
		images=append(images,raw)
	}
	return images
}

func autopilotBlueskyTextPosts(data []byte, at int64) ([]jx.M, error) {
	return autopilotBlueskyDirectPosts(data,at,false)
}

func autopilotBlueskyDirectPosts(data []byte, at int64, allowImage bool) ([]jx.M, error) {
	var response struct {
		Posts []struct {
			URI    string            `json:"uri"`
			Labels []json.RawMessage `json:"labels"`
			Embed  json.RawMessage   `json:"embed"`
			Author struct {
				DID         string            `json:"did"`
				DisplayName string            `json:"displayName"`
				Labels      []json.RawMessage `json:"labels"`
			} `json:"author"`
			Record struct {
				Type      string          `json:"$type"`
				Text      string          `json:"text"`
				CreatedAt string          `json:"createdAt"`
				Embed     json.RawMessage `json:"embed"`
				Reply     json.RawMessage `json:"reply"`
				Labels    json.RawMessage `json:"labels"`
			} `json:"record"`
		} `json:"posts"`
	}
	if err := json.Unmarshal(data, &response); err != nil {
		return nil, err
	}
	if response.Posts == nil {
		return nil, errors.New("unrecognized Bluesky post search")
	}
	var out []jx.M
	seen := map[string]bool{}
	hasValue := func(raw json.RawMessage) bool { return len(raw) > 0 && string(raw) != "null" }
	for _, row := range response.Posts {
		did := row.Author.DID
		prefix := "at://" + did + "/app.bsky.feed.post/"
		if !blueskyDID.MatchString(did) || !strings.HasPrefix(row.URI, prefix) ||
			row.Record.Type != "app.bsky.feed.post" || len(row.Labels) > 0 || len(row.Author.Labels) > 0 ||
			hasValue(row.Record.Reply) || hasValue(row.Record.Labels) {
			continue
		}
		image := ""
		var images []string
		if hasValue(row.Record.Embed) || hasValue(row.Embed) {
			if !allowImage {continue}
			images=autopilotBlueskyImages(row.Record.Embed,row.Embed,did)
			if len(images)==0 {continue}
			image=images[0]
		}
		key := strings.TrimPrefix(row.URI, prefix)
		stamp, err := time.Parse(time.RFC3339Nano, row.Record.CreatedAt)
		if !autopilotBlueskyRecordKey.MatchString(key) || err != nil || seen[row.URI] ||
			stamp.Unix() > at+300 || IsPostOutdated(stamp.Unix(), at, 2) {
			continue
		}
		profile := "https://bsky.app/profile/" + did
		source := "rss:" + profile + "/rss"
		post := searchPost(PlatformRSS, source, profile, "", strings.TrimSpace(row.Record.Text), image, "", profile+"/post/"+key, stamp.Unix())
		post["source"] = row.Author.DisplayName
		if len(images)>1 {
			post["images"]=images
			if !autopilotDirectComplexInput(source,post,at) {continue}
		} else if image!="" {
			if !autopilotDirectImageInput(source,post,at) {continue}
		} else if len(autopilotSafePostHints(source, []jx.M{post}, at)) != 1 {
			continue
		}
		seen[row.URI] = true
		out = append(out, post)
		if len(out) >= 25 {
			break
		}
	}
	return out, nil
}

const autopilotBlueskyAPI = "https://public.api.bsky.app/xrpc/"

var errAutopilotBlueskySearchRestricted = errors.New("Bluesky global post search requires access")
var errAutopilotBlueskyFeedRateLimited = errors.New("Bluesky public feed rate limited")
var errAutopilotBlueskyFeedRestricted = errors.New("Bluesky public feed restricted")

// Use the ordinary bounded public fetch path. Preserve the actual HTTP
// status so the fallback stops, rather than moving to more authors, when
// the provider rate-limits or restricts access.
func (u *U) autopilotBlueskyFeedJSON(raw string) ([]byte, error) {
	r, err := u.FetchPublic(raw, FetchOpts{MaxBytes: 2 << 20, Timeout: 6 * time.Second, UserAgent: HTTPUA, Headers: map[string]string{"Accept": "application/json"}})
	if err != nil {
		return nil, err
	}
	switch r.Status {
	case http.StatusTooManyRequests:
		return nil, errAutopilotBlueskyFeedRateLimited
	case http.StatusUnauthorized, http.StatusForbidden:
		return nil, errAutopilotBlueskyFeedRestricted
	}
	if !r.OK || r.Status == http.StatusPartialContent {
		return nil, fmt.Errorf("Bluesky author feed HTTP %d", r.Status)
	}
	return r.Bytes, nil
}
var autopilotBlueskyPostSearchPause struct {
	sync.Mutex
	until time.Time
}

// Only pause the restricted global post search, not public actor or feed reads.
func (u *U) autopilotBlueskySearchData(query string) ([]byte, error) {
	autopilotBlueskyPostSearchPause.Lock()
	paused := time.Now().Before(autopilotBlueskyPostSearchPause.until)
	autopilotBlueskyPostSearchPause.Unlock()
	if paused {
		return nil, errAutopilotBlueskySearchRestricted
	}
	endpoint := autopilotBlueskyAPI + "app.bsky.feed.searchPosts?limit=25&sort=latest&q=" + url.QueryEscape(query)
	r, err := u.FetchPublic(endpoint, FetchOpts{MaxBytes: 2 << 20, Timeout: 12*time.Second, UserAgent: HTTPUA, Headers: map[string]string{"Accept": "application/json"}})
	if err != nil {
		return nil, err
	}
	if r.Status == http.StatusUnauthorized || r.Status == http.StatusForbidden {
		autopilotBlueskyPostSearchPause.Lock()
		autopilotBlueskyPostSearchPause.until = time.Now().Add(6*time.Hour)
		autopilotBlueskyPostSearchPause.Unlock()
		return nil, errAutopilotBlueskySearchRestricted
	}
	if !r.OK || r.Status == http.StatusPartialContent {
		return nil, fmt.Errorf("Bluesky post search HTTP %d", r.Status)
	}
	return r.Bytes, nil
}

// An author feed may include reposts and replies. Only a record written by
// the requested stable DID is eligible, not a quoted or republished record.
func autopilotBlueskyAuthorTextPosts(data []byte, did string, at int64) ([]jx.M, error) {
	if !blueskyDID.MatchString(did) {
		return nil, errors.New("invalid Bluesky author")
	}
	var response struct {
		Feed []struct {
			Post json.RawMessage `json:"post"`
			Reason json.RawMessage `json:"reason"`
			Reply json.RawMessage `json:"reply"`
		} `json:"feed"`
	}
	if err := json.Unmarshal(data, &response); err != nil {
		return nil, err
	}
	if response.Feed == nil {
		return nil, errors.New("unrecognized Bluesky author feed")
	}
	records := make([]json.RawMessage, 0, len(response.Feed))
	for _, row := range response.Feed {
		if (len(row.Reason)>0 && string(row.Reason)!="null") || (len(row.Reply)>0 && string(row.Reply)!="null") {
			continue
		}
		if len(row.Post)>0 {
			records = append(records,row.Post)
		}
	}
	body, err := json.Marshal(map[string][]json.RawMessage{"posts":records})
	if err != nil {
		return nil, err
	}
	posts, err := autopilotBlueskyDirectPosts(body, at,true)
	if err != nil {
		return nil, err
	}
	var out []jx.M
	for _, post := range posts {
		if jx.Str(post,"source_key") == "rss:https://bsky.app/profile/"+did+"/rss" {
			out = append(out,post)
		}
	}
	return out,nil
}

// A bounded fallback uses public actor search and author feeds. The
// individual posts still go through the existing independent AI gate.
func autopilotBlueskyAuthorFallback(query string, at int64, fetch func(string)([]byte,error)) ([]jx.M,error) {
	return autopilotBlueskyAuthorFallbackAt(query, at, 0, fetch)
}

const autopilotBlueskyAuthorWindow = 6

// Explore a whole new window on the next pass instead of spending five
// of six requests on the same authors. Shift subsequent rounds by one
// so early success cannot permanently hide the end of a window.
func autopilotBlueskyAuthorOffset(count int, turn int64) int {
	if count <= 1 {
		return 0
	}
	turn = max(int64(0), turn)
	windows := int64((count + autopilotBlueskyAuthorWindow - 1) / autopilotBlueskyAuthorWindow)
	return int((turn%windows*autopilotBlueskyAuthorWindow + (turn/windows)%int64(count)) % int64(count))
}

func autopilotBlueskyAuthorFallbackAt(query string, at, turn int64, fetch func(string) ([]byte, error)) ([]jx.M, error) {
	body,err := fetch(autopilotBlueskyAPI+"app.bsky.actor.searchActors?limit=12&q="+url.QueryEscape(query))
	if err!=nil {
		return nil,err
	}
	actors,err:=discoveryBlueskyActors(body)
	if err!=nil {
		return nil,err
	}
	// Prefer authors whose public metadata supports the search intent,
	// without excluding indirect or multilingual matches. Directory order
	// is not proof of content quality or activity.
	matches := func(c DiscoveryCandidate) bool {
		return discoveryQueryEvidenceMatch(query, jx.Str(c.Info, "title")+" "+jx.Str(c.Info, "handle")+" "+jx.Str(c.Info, "description"))
	}
	sort.SliceStable(actors, func(i, j int) bool { return matches(actors[i]) && !matches(actors[j]) })
	// Rotate the ranked actor window across attempts. A stable directory
	// can put inactive accounts first forever, hiding recent publishers.
	// Keep the same six-fetch cap and original-post identity checks.
	if len(actors) > 1 {
		offset := autopilotBlueskyAuthorOffset(len(actors), turn)
		actors = append(append([]DiscoveryCandidate(nil), actors[offset:]...), actors[:offset]...)
	}
	seen := map[string]bool{}
	var out []jx.M
	var lastErr error
	attempted, usefulAuthors := 0, 0
	for _, actor:=range actors {
		did:=autopilotBlueskyProfileDID(strings.TrimSuffix(actor.ID,"/rss"))
		if did=="" || seen[did] {
			continue
		}
		seen[did]=true
		// The previous three-author cap often exhausted the entire
		// search on inactive accounts. Stop early when diverse useful
		// material is available, otherwise inspect at most six authors.
		if attempted >= autopilotBlueskyAuthorWindow || (len(out) >= 6 && usefulAuthors >= 3) {
			break
		}
		attempted++
		data,err:=fetch(autopilotBlueskyAPI+"app.bsky.feed.getAuthorFeed?limit=12&filter=posts_no_replies&actor="+url.QueryEscape(did))
		if err != nil {
			lastErr = err
			if errors.Is(err, errAutopilotBlueskyFeedRateLimited) || errors.Is(err, errAutopilotBlueskyFeedRestricted) ||
				errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				break
			}
			continue
		}
		posts,err:=autopilotBlueskyAuthorTextPosts(data,did,at)
		if err!=nil {
			lastErr=err
			continue
		}
		if len(posts) > 0 {
			usefulAuthors++
		}
		out=append(out,posts...)
	}
	// An empty result from a subset of authors cannot establish that the
	// search was empty when another author failed or the provider blocked us.
	// Keep already collected valid posts when there is useful partial output.
	if len(out) == 0 && lastErr != nil {
		return nil, lastErr
	}
	return out,nil
}

func (u *U) autopilotSearchBlueskyPosts(query string, turns ...int64) ([]jx.M, error) {
	turn := int64(0)
	if len(turns) > 0 {
		turn = turns[0]
	}
	data, err := u.autopilotBlueskySearchData(query)
	at := time.Now().Unix()
	if errors.Is(err, errAutopilotBlueskySearchRestricted) {
		return autopilotBlueskyAuthorFallbackAt(query, at, turn, u.autopilotBlueskyFeedJSON)
	}
	if err != nil {
		return nil, err
	}
	posts, err := autopilotBlueskyDirectPosts(data, at,true)
	if err == nil && len(posts) == 0 {
		return autopilotBlueskyAuthorFallbackAt(query, at, turn, u.autopilotBlueskyFeedJSON)
	}
	return posts, err
}
