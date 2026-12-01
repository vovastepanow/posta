package posta

import (
	"context"
	"errors"
	"time"

	"posta/internal/jx"
)

const autopilotCachedDiscoveryMaxSources = 24

// Review already paid for these public listing reads. Reconsider their
// individual posts independently of the publisher's thematic verdict.
// This path neither fetches a new URL nor records a new collection pass.
func (a *App) autopilotCachedDiscoveryPosts(ctx context.Context, job *autopilotJob) (map[string][]jx.M, error) {
	out := map[string][]jx.M{}
	if !validAutopilotPublicJob(job) || job.Scope != autopilotAutoScope || job.Kind != autopilotAutoKind ||
		a.autopilotListings == nil || a.DB == nil {
		return out, nil
	}
	at := time.Now()
	rows, err := a.DB.Pool.Query(ctx, `SELECT p.source_id, max(p.fetched_at)
		FROM source_autopilot_collection_passes p
		JOIN source_autopilot_sources s USING(scope,topic_key,source_id)
		WHERE p.scope=$1 AND p.topic_key=$2 AND p.fetched_at >= $3 AND p.fetched_count > 0
		AND NOT EXISTS (SELECT 1 FROM source_autopilot_overrides o
			WHERE o.scope=$1 AND o.topic_key=$2 AND o.source_id=p.source_id
			AND o.owner_id='' AND o.decision='excluded')
		GROUP BY p.source_id ORDER BY max(p.fetched_at) DESC,p.source_id LIMIT $4`,
		job.Scope, job.TopicKey, at.Add(-autopilotListingTTL).Unix(), autopilotCachedDiscoveryMaxSources)
	if err != nil {
		return nil, err
	}
	var sources []string
	for rows.Next() {
		var source string
		var fetched int64
		if err = rows.Scan(&source, &fetched); err != nil {
			rows.Close()
			return nil, err
		}
		sources = append(sources, source)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	u := a.User(ctx, "", nil)
	for _, source := range sources {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		platform, id, _, ok := autopilotSourceParts(source)
		if !ok || u.UASourceBlocked(source, nil) != "" {
			continue
		}
		switch platform {
		case PlatformTelegram:
			ok = a.TBool("search_telegram")
		case PlatformVK:
			ok = a.TBool("search_vk")
		case PlatformOK:
			ok = a.TBool("autopilot_search_ok")
		case PlatformTikTok:
			ok = a.TBool("autopilot_search_tiktok")
		}
		if !ok {
			continue
		}
		res, ok := Mem[FetchResultURL](a.autopilotListings, source)
		if !ok {
			continue
		}
		// Parse a copy of the exact cached public response.
		res.Bytes = append([]byte(nil), res.Bytes...)
		for _, post := range autopilotCachedListingCandidates(platform, id, source, res, at.Unix()) {
			if !a.publicContentExcluded(post) && !u.analysisPrivate(job.Topic, post) {
				out[platform] = append(out[platform], post)
			}
		}
	}
	return out, nil
}

func autopilotCachedListingCandidates(platform, id, source string, res FetchResultURL, at int64) []jx.M {
	if !res.OK || res.Status == 206 || len(res.Bytes) == 0 || len(res.Bytes) > autopilotListingMaxBytes {
		return nil
	}
	// The listing was cached by the public review reader after origin
	// validation, never by an authenticated personal collection.
	posts, reason := autopilotParseReviewListing(platform, id, id, res)
	if reason != "" {
		return nil
	}
	var out []jx.M
	seen := map[string]bool{}
	for _, post := range posts {
		key := CandidatePostKey(post)
		if key == "" || seen[key] || !autopilotPostMatchesSource(source, post) {
			continue
		}
		// The same conservative admission-input filters as direct search.
		if len(autopilotSafePostHints(source, []jx.M{post}, at)) == 0 &&
			!autopilotDirectImageInput(source, post, at) && !autopilotDirectComplexInput(source, post, at) {
			continue
		}
		seen[key] = true
		out = append(out, post)
	}
	return out
}

// Backpressure protects the review queue, not the content pool. A cycle
// dedicated to draining that queue may independently assess the listings
// it has already read, using the same limits and proof checks as search.
// No extra external search, source nomination, or collection pass.
func (a *App) autopilotAssessCachedBacklog(ctx context.Context, job *autopilotJob) error {
	if job != nil && IsPreparedTopic(job.Topic) {
		return nil
	}
	if !validAutopilotPublicJob(job) || job.Scope != autopilotAutoScope || job.Kind != autopilotAutoKind || a.LLM == nil {
		return nil
	}
	if err := autopilotBudgetError(ctx); err != nil {
		return err
	}
	posts, err := a.autopilotCachedDiscoveryPosts(ctx, job)
	if err != nil {
		return err
	}
	if len(posts) == 0 {
		return nil
	}
	checkpoint := jx.Unmarshal(job.Checkpoint)
	if checkpoint == nil {
		checkpoint = jx.M{}
	}
	turn := jx.Int(checkpoint, "cached_backlog_turn")
	checkpoint["cached_backlog_turn"] = turn + 1
	checkpoint["last_cached_backlog_at"] = time.Now().Unix()
	count := 0
	for _, items := range posts {
		count += len(items)
	}
	checkpoint["last_cached_backlog_posts"] = count
	job.Checkpoint = jx.Marshal(checkpoint)
	if err := saveAutopilotCheckpoint(ctx, a.DB, job); err != nil {
		return err
	}
	excluded, err := a.autopilotSearchExclusions(ctx, job)
	if err != nil {
		return err
	}
	candidates, _, media, err := a.autopilotPrepareDirectCandidates(ctx, job, posts, job.Topic, autopilotDirectMaxPerRun*autopilotPostHintLimit, turn, excluded)
	if err != nil {
		return err
	}
	resultErr := a.autopilotAssessDirectPosts(ctx, job, candidates)
	if ctx.Err() == nil && autopilotBudgetError(ctx) == nil && !errors.Is(resultErr, errAutopilotLeaseLost) {
		resultErr = errors.Join(resultErr, a.autopilotAssessDirectImages(ctx, job, media))
	}
	if ctx.Err() == nil && autopilotBudgetError(ctx) == nil && !errors.Is(resultErr, errAutopilotLeaseLost) {
		resultErr = errors.Join(resultErr, a.autopilotAssessDirectComplex(ctx, job, media))
	}
	return resultErr
}
