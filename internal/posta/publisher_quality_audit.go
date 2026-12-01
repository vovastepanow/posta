package posta

import (
	"context"
	"fmt"
	"strings"
	"time"

	"posta/internal/jx"
)

// PublisherQualityAudit reads the production publisher routes and recent feed
// samples without source admission, editorial/model calls or pool delivery.
// It deliberately retains bad and unavailable results for human review.
func (a *App) PublisherQualityAudit(ctx context.Context, topic, facet string) (jx.M, error) {
	prepared := preparedTopicByTitle(topic)
	if prepared == nil || !contains(prepared.Queries, facet) {
		return nil, fmt.Errorf("unknown prepared topic/facet")
	}
	u := a.User(ctx, "", nil)
	var enabled []string
	byName := map[string]autopilotSearchBackend{}
	for _, b := range autopilotSearchRegistry {
		if u.TBool(b.setting) {
			enabled = append(enabled, b.name)
			byName[b.name] = b
		}
	}
	order := preparedPublisherBackendOrder(topic, facet, enabled, 1)
	routes := []jx.M{}
	lists := [][]DiscoveryCandidate{}
	for _, name := range order[:min(2, len(order))] {
		query := preparedPublisherQuery(topic, facet, name)
		var candidates []DiscoveryCandidate
		var err error
		if name == "Telegram" {
			args := preparedTelegramBrowse(topic, facet, 1)
			candidates, err = u.autopilotTelegramIndexRequestArgs(query, args)
		} else {
			candidates = byName[name].search(u, query, topic, 1, map[string]bool{})
		}
		route := jx.M{"backend": name, "query": query, "candidates": candidates}
		if err != nil {
			route["error"] = err.Error()
		}
		routes = append(routes, route)
		lists = append(lists, candidates)
	}
	var selected []DiscoveryCandidate
	seen := map[string]bool{}
	for i := 0; i < 30 && len(selected) < 8; i++ {
		for _, list := range lists {
			if i >= len(list) {
				continue
			}
			c := list[i]
			source, ok := autopilotCandidateID(c)
			if ok && !seen[source] {
				seen[source] = true
				selected = append(selected, c)
			}
			if len(selected) == 8 {
				break
			}
		}
	}
	feeds := []jx.M{}
	for _, c := range selected[:min(3, len(selected))] {
		source, _ := autopilotCandidateID(c)
		platform, id, _, ok := autopilotSourceParts(source)
		if !ok {
			continue
		}
		feed := id
		if platform != PlatformRSS {
			feed = source
		}
		res := u.readPublisherListing(feed)
		posts, reason := autopilotParseReviewListing(platform, id, feed, res)
		sampled := []jx.M{}
		for _, p := range posts[:min(8, len(posts))] {
			sampled = append(sampled, jx.M{"url": jx.Str(p, "url"), "excerpt": trimRunes(strings.TrimSpace(PostCaptionForAI(p)), 1600),
				"posted_at": p["posted_at"], "image": p["image"], "video": p["video"], "gallery": p["gallery"]})
		}
		feeds = append(feeds, jx.M{"source": source, "name": jx.Str(c.Info, "title"), "http_status": res.Status, "reason": reason, "recent_posts": sampled})
	}
	return jx.M{"captured_at": time.Now().UTC(), "topic": topic, "facet": facet, "turn": 1, "routes": routes, "selected": selected, "feeds": feeds}, nil
}

// PublisherLiveRetrievalAudit exercises production publication discovery and
// native feed readers, then the production ranker. It does not admit sources,
// stage posts, run editorial assessment or modify the shared publication index.
func (a *App) PublisherLiveRetrievalAudit(ctx context.Context, topic, query string, captureOnly ...bool) (jx.M, error) {
	u := a.User(withAutopilotSearchFetchCap(ctx, 120), "", nil)
	job := &autopilotJob{Topic: topic, Scope: autopilotAutoScope, Kind: autopilotAutoKind}
	statuses := map[string]string{}
	u.discoverySearchObservation = func(backend, _ string, status string) { recordAutopilotBackendStatus(statuses, backend, status) }
	publicationRoute := func() []DiscoveryCandidate {
		posts, _ := a.autopilotSearchPublicationPosts(u.Ctx, job, preparedPublisherQuery(topic, query, "posts"), statuses)
		return autopilotCandidatesFromPosts(posts, now(), 12)
	}
	// Production's Telegram readers require an active job lease. The audit
	// uses the same public requests directly, without inventing a live lease.
	var backends []func() []DiscoveryCandidate
	enabled := []string{}
	byName := map[string]autopilotSearchBackend{}
	for _, b := range autopilotSearchRegistry {
		if u.TBool(b.setting) {
			enabled = append(enabled, b.name)
			byName[b.name] = b
		}
	}
	order := autopilotSearchBackendOrder(enabled, nil, 1)
	if IsPreparedTopic(topic) {
		order = preparedPublisherBackendOrder(topic, query, enabled, 1)
	}
	for _, name := range order {
		backend := byName[name]
		backends = append(backends, func() []DiscoveryCandidate {
			if backend.name == "Telegram" {
				actualQuery := preparedPublisherQuery(topic, query, backend.name)
				posts, postErr := u.autopilotTelegramPostSearchRequest(actualQuery)
				directory, argsErr := u.autopilotTelegramIndexRequestArgs(actualQuery, preparedTelegramBrowse(topic, actualQuery, 1))
				if postErr != nil {
					statuses["telegram_posts_error"] = postErr.Error()
				}
				if argsErr != nil {
					statuses["telegram_directory_error"] = argsErr.Error()
				}
				return autopilotDirectoryWindow(autopilotInterleaveSearchResults([][]DiscoveryCandidate{posts, directory}), nil)
			}
			return backend.search(u, preparedPublisherQuery(topic, query, backend.name), topic, 1, nil)
		})
	}
	backends = append([]func() []DiscoveryCandidate{publicationRoute}, backends...)
	candidates := autopilotRunSearchBackendsAdaptiveKnown(u.Ctx, 0, backends, 3, 12, nil)
	feeds := []jx.M{}
	for _, candidate := range candidates[:min(12, len(candidates))] {
		source, ok := autopilotCandidateID(candidate)
		if !ok {
			continue
		}
		platform, id, _, _ := autopilotSourceParts(source)
		feed := source
		if platform == PlatformRSS {
			feed = id
		}
		res := u.readPublisherListing(feed)
		posts, reason := autopilotParseReviewListing(platform, id, feed, res)
		sampled := []jx.M{}
		for _, p := range posts[:min(8, len(posts))] {
			sampled = append(sampled, jx.M{"url": jx.Str(p, "url"), "excerpt": trimRunes(PostCaptionForAI(p), 1600), "posted_at": p["posted_at"], "image": p["image"], "video": p["video"]})
		}
		feeds = append(feeds, jx.M{"source": source, "name": jx.Str(candidate.Info, "title"), "http_status": res.Status, "reason": reason, "queries": []string{query}, "recent_posts": sampled})
	}
	if len(captureOnly) > 0 && captureOnly[0] {
		return jx.M{"topic": topic, "query": query, "captured_at": time.Now().UTC(), "feeds": feeds, "backend_statuses": statuses, "candidates": candidates}, nil
	}
	result, err := a.PublisherRetrievalReplay(ctx, topic, query, feeds)
	result["captured_at"] = time.Now().UTC()
	result["backend_statuses"] = statuses
	result["feeds"] = feeds
	return result, err
}
