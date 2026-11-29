package posta

import (
	"encoding/json"
	"errors"
	"net/url"
	"strconv"
	"strings"
	"time"

	"posta/internal/jx"
)

func autopilotRutubeSearchCandidates(r FetchResultURL, at int64) ([]DiscoveryCandidate, error) {
	p, err := url.Parse(r.URL)
	if !r.OK || r.Status == 206 || err != nil || p.Scheme != "https" || p.Host != "rutube.ru" || p.User != nil || p.Fragment != "" || p.Path != "/api/search/video/" {
		return nil, errors.New("Rutube search unavailable")
	}
	var envelope struct {
		Results []json.RawMessage `json:"results"`
	}
	if err := json.Unmarshal(r.Bytes, &envelope); err != nil || envelope.Results == nil {
		return nil, errors.New("unrecognized Rutube search response")
	}
	posts, err := RutubeParse(r.Bytes)
	if err != nil {
		return nil, err
	}
	// Video search is a directory hint. Niche tutorials may be months old
	// while their publishers still release fresh content. Normal review
	// verifies the actual channel and fresh supply before any admission.
	return autopilotCandidatesFromPostsWithin(map[string][]jx.M{PlatformRutube: posts}, at, 8, autopilotSourceQualityDays), nil
}

func autopilotRutubeSearchPage(query string, page int, at int64, fetch func(string, int64, time.Duration, string) FetchResultURL) ([]DiscoveryCandidate, error) {
	page = max(1, page)
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, nil
	}
	raw := "https://rutube.ru/api/search/video/?query=" + url.QueryEscape(query) + "&page=" + strconv.Itoa(page)
	r := fetch(raw, 3<<20, 15*time.Second, HTTPUA)
	final, err := url.Parse(r.URL)
	if err != nil || final.Query().Get("query") != query || final.Query().Get("page") != strconv.Itoa(page) {
		return nil, errors.New("Rutube search query or page unverified")
	}
	return autopilotRutubeSearchCandidates(r, at)
}

func (u *U) autopilotFindRutube(query string, turns ...int64) []DiscoveryCandidate {
	page := 1
	if len(turns) > 0 {
		page += int(max(int64(0), turns[0]) % searchPageRotate)
	}
	out, err := autopilotRutubeSearchPage(query, page, time.Now().Unix(), u.RSSGet)
	status := "unavailable"
	if err == nil {
		status = "empty"
		if len(out) > 0 {
			status = "ok"
		}
	}
	if u.discoverySearchObservation != nil {
		u.discoverySearchObservation("rutube", query, status)
	}
	return out
}
