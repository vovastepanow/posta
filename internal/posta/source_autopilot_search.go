package posta

import (
	"context"
	"errors"
	"strings"
	"time"

	"posta/internal/config"
	"posta/internal/jx"
)

// Both the scheduler and the public diagnostics use this readiness rule.
// $3 is the observation timestamp in their source queue queries.
const autopilotCandidateReadySQL = `state='candidate' AND (next_check_at <= $3 OR reason='probation_full' OR
	(reason IN ('feed_unavailable','insufficient_fresh_samples') AND checked_at < $3-3600))`

func (a *App) autopilotShadowSearch(ctx context.Context, job *autopilotJob) error {
	if !validAutopilotPublicJob(job) {
		return errors.New("invalid public topic job")
	}
	if a.TopicIsRestricted(job.Topic) {
		return errors.New("restricted_profile")
	}
	if err := a.rebuildPreparedPublisherSearch(ctx, job); err != nil {
		return err
	}
	if err := a.autopilotMarkPhase(ctx, job, "prepare"); err != nil {
		return err
	}
	// Bring the old "waiting for approval" suggestions into this same
	// auditable review queue before searching for yet more sources.
	// Never activate topics or the main post parser on the user's behalf.
	if err := a.autopilotMarkPhase(ctx, job, "prepare_legacy"); err != nil {
		return err
	}
	if _, err := a.autopilotImportLegacyPending(ctx, job, 60); err != nil {
		return err
	}
	if err := a.autopilotQueueFullRecheck(ctx, job); err != nil {
		return err
	}
	if job.Scope == autopilotAutoScope {
		// Source suggestions originating from fully accepted posts enter the
		// same candidate verification queue as backend discoveries.
		if err := a.autopilotMarkPhase(ctx, job, "prepare_hints"); err != nil {
			return err
		}
		if !a.TBool("publisher_content_search") {
			if err := a.autopilotConsumeSourceHints(ctx, job, 20); err != nil {
				return err
			}
			if err := a.autopilotConsumeCitations(ctx, job); err != nil {
				return err
			}
			if err := a.autopilotNominateIndexedSources(ctx, job, 8); err != nil {
				return err
			}
		}
		if err := a.autopilotMarkPhase(ctx, job, "prepare_projection"); err != nil {
			return err
		}
		if err := a.reconcileAutopilotProjections(ctx, job); err != nil {
			return err
		}
		if err := a.autopilotMarkPhase(ctx, job, "prepare_delivery"); err != nil {
			return err
		}
		if err := a.deliverAutopilotTopicContent(ctx, job); err != nil {
			return err
		}
	}
	if err := a.autopilotMarkPhase(ctx, job, "review"); err != nil {
		return err
	}
	// Existing trials get first access to the budget; broad search must not
	// indefinitely starve their evaluation or projection after a restart.
	if err := a.autopilotReviewShadowCandidates(ctx, job, 4); err != nil {
		return a.autopilotFinishReview(ctx, job, err)
	}
	if job.Scope == autopilotAutoScope {
		if err := a.reconcileAutopilotProjections(ctx, job); err != nil {
			return err
		}
		if err := a.deliverAutopilotTopicContent(ctx, job); err != nil {
			return err
		}
	}
	// Do not grow a raw candidate backlog indefinitely. In auto mode,
	// periodically reserve a narrow search for actual posts instead: a large
	// or temporarily blocked queue must not prevent useful content delivery.
	directOnly := false
	{
		var dueCandidates, dueReaudit, pendingBatches int
		if err := a.DB.Pool.QueryRow(ctx, `SELECT
			count(*) FILTER (WHERE `+autopilotCandidateReadySQL+`),
			count(*) FILTER (WHERE evidence ? 'review_policy_v3_scheduled' AND NOT (evidence ? 'review_policy_v3_checked') AND next_check_at <= $3),
			count(*) FILTER (WHERE state IN ('probation','active') AND reason='review_batch_pending')
			FROM source_autopilot_sources
			WHERE scope=$1 AND topic_key=$2
			AND NOT EXISTS (SELECT 1 FROM source_autopilot_overrides o WHERE (o.scope=$1 OR ($1='public:shadow' AND o.scope='public'))
				AND o.owner_id='' AND o.topic_key=$2 AND o.source_id=source_autopilot_sources.source_id AND o.decision='excluded')`,
			job.Scope, job.TopicKey, time.Now().Unix()).Scan(&dueCandidates, &dueReaudit, &pendingBatches); err != nil {
			return err
		}
		lastSearch := jx.Int(jx.Unmarshal(job.Checkpoint), "last_search_at")
		at := time.Now().Unix()
		directOnly = !a.TBool("publisher_content_search") && !IsPreparedTopic(job.Topic) && autopilotBacklogDirectSearch(job.Scope, dueCandidates, lastSearch, at)
		if (jx.Int(jx.Unmarshal(job.Checkpoint), "prepared_retrieval_v") == 1 && autopilotPreparedSupplyFirst(job.Topic, pendingBatches+dueCandidates, lastSearch, at)) || (!directOnly && (autopilotShouldDrainCandidateBacklog(dueCandidates) ||
			autopilotShouldDrainReaudit(dueReaudit, lastSearch, at))) {
			if err := a.autopilotMarkPhase(ctx, job, "review"); err != nil {
				return err
			}
			// A backlog-only pass still has the fresh listings from the
			// first review batch. Use them before their cache expires;
			// this never launches new directory or native post searches.
			cacheErr := a.autopilotAssessCachedBacklog(ctx, job)
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if errors.Is(cacheErr, errAutopilotLeaseLost) {
				return cacheErr
			}
			if err := a.deliverAutopilotDirectTopicContent(ctx, job); err != nil {
				return errors.Join(cacheErr, err)
			}
			if budgetErr := autopilotBudgetError(ctx); budgetErr != nil {
				return errors.Join(cacheErr, budgetErr)
			}
			return errors.Join(cacheErr, a.autopilotFinishReview(ctx, job, a.autopilotReviewShadowCandidates(ctx, job, 30)))
		}
	}
	// An unavailable assessment is inconclusive for that source, not proof that
	// discovery as a whole is unavailable. Continue to public search so a single
	// failed model call cannot starve all new candidates. The model and fetch
	// budgets still bound subsequent work in this cycle.
	if err := a.autopilotMarkPhase(ctx, job, "search"); err != nil {
		return err
	}
	query, err := a.autopilotChooseQuery(ctx, job)
	if err != nil {
		return err
	}
	job.SearchQuery = query
	if err := saveAutopilotCheckpoint(ctx, a.DB, job); err != nil {
		return err
	}
	var searchErr error
	var sourceSearchCount, directSourceCount, enabledBackends, matchedPosts int
	var lastSearchSourceIDs []string
	var newSourceCount int
	var sourceIdentityCountsAvailable bool
	var statuses map[string]string
	directAttempted := false
	searchOutcome := "not_started"
	checkpoint := jx.Unmarshal(job.Checkpoint)
	if checkpoint == nil {
		checkpoint = jx.M{}
	}
	checkpoint["last_cached_feed_posts"] = 0
	job.Checkpoint = jx.Marshal(checkpoint)
	err = a.autopilotShadowSearchWith(ctx, job, func(ctx context.Context) ([]DiscoveryCandidate, error) {
		// Explore multiple platforms until a useful pool is found. Keep a
		// generous per-cycle safety ceiling so a broken backend cannot loop
		// indefinitely, while reserving the daily budget for source reviews.
		searchCtx := withAutopilotSearchFetchCap(ctx, 120)
		u := a.User(searchCtx, "", nil)
		statuses = map[string]string{}
		u.discoverySearchObservation = func(backend, _ string, result string) {
			recordAutopilotBackendStatus(statuses, backend, result)
		}
		turn := jx.Int(jx.Unmarshal(job.Checkpoint), "query_turn")
		// Spend a bounded share of the existing search budget on finding
		// actual publications before scanning publisher directories. Only
		// independently admitted posts nominate their authors here. Broad
		// source search remains available for image/video and cold-start
		// topics or when the text classifier is unavailable.
		var verified, postNominations []DiscoveryCandidate
		var directErr error
		if job.Scope == autopilotAutoScope && !a.TBool("publisher_content_search") && !IsPreparedTopic(job.Topic) && ctx.Err() == nil && autopilotBudgetError(ctx) == nil {
			directAttempted = true
			// Count configured direct adapters separately from directory routes.
			// The same platform may participate in both independent paths.
			for _, setting := range []string{"search_bluesky", "search_vc", "search_lemmy", "search_mastodon", "search_rutube"} {
				if a.TBool(setting) {
					enabledBackends++
				}
			}
			postCtx := withAutopilotSearchFetchCap(searchCtx, 30)
			postCandidates, nominations, imageCandidates, postErr := a.autopilotFindSourcesFromPosts(postCtx, job, query, autopilotDirectMaxPerRun*autopilotPostHintLimit, statuses)
			if !directOnly {
				postNominations = nominations
			}
			directErr = postErr
			if directErr == nil {
				directErr = a.autopilotAssessDirectPosts(ctx, job, postCandidates)
			}
			if postErr == nil && ctx.Err() == nil && autopilotBudgetError(ctx) == nil {
				directErr = errors.Join(directErr, a.autopilotAssessDirectImages(ctx, job, imageCandidates))
			}
			if postErr == nil && ctx.Err() == nil && autopilotBudgetError(ctx) == nil {
				directErr = errors.Join(directErr, a.autopilotAssessDirectComplex(ctx, job, imageCandidates))
			}
			if postErr == nil && ctx.Err() == nil {
				var verifyErr error
				verified, verifyErr = a.autopilotVerifiedDirectSources(ctx, job, postCandidates)
				directErr = errors.Join(directErr, verifyErr)
			}
			directSourceCount = len(verified)
		}
		// Keep exploration across platforms. Raw directory hits are
		// still unverified and never bypass the normal probation gate.
		known, knownErr := a.autopilotKnownSearchSources(ctx, job)
		if knownErr != nil {
			return verified, knownErr
		}
		var raw []DiscoveryCandidate
		if !directOnly {
			backends := u.autopilotPlannedSearchBackends(query, job.Topic, turn, known, jx.Map(jx.Unmarshal(job.Checkpoint), "search_backend_scores"))
			enabledBackends += len(backends)
			// The planner already orders exploitation and exploration. Search
			// for a reviewable batch, not a volume target of 64 raw identities.
			if a.TBool("publisher_content_search") && job.Scope == autopilotAutoScope {
				var retrieveErr error
				var selection publisherSearchResult
				selection, retrieveErr = a.retrievePublishers(searchCtx, u, job.Topic, query, backends, known, statuses)
				raw = selection.Sources
				for _, posts := range selection.Posts {
					matchedPosts += len(posts)
				}
				if retrieveErr != nil && len(raw) == 0 && len(selection.Posts) == 0 {
					searchOutcome = "unavailable"
					return nil, retrieveErr
				}
				// Only publication matches enter full assessment. A useful post
				// from a mixed feed never nominates that entire author.
				directAttempted = true
				excluded, err := a.autopilotSearchExclusions(ctx, job)
				if err != nil {
					return nil, err
				}
				postCandidates, _, mediaCandidates, err := a.autopilotPrepareDirectCandidates(ctx, job, selection.Posts, query, autopilotDirectMaxPerRun*2, turn, excluded)
				if err != nil {
					return nil, err
				}
				directErr = errors.Join(retrieveErr, a.autopilotAssessDirectPosts(ctx, job, postCandidates))
				if ctx.Err() == nil {
					directErr = errors.Join(directErr, a.autopilotAssessDirectImages(ctx, job, mediaCandidates))
				}
				if ctx.Err() == nil {
					directErr = errors.Join(directErr, a.autopilotAssessDirectComplex(ctx, job, mediaCandidates))
				}
				checkpoint = jx.Unmarshal(job.Checkpoint)
				checkpoint["prepared_retrieval_v"] = 1
				job.Checkpoint = jx.Marshal(checkpoint)
			} else if IsPreparedTopic(job.Topic) {
				// Seek publisher diversity, not the first eight entries of a
				// single directory. Do not query arbitrary post-search corpora.
				raw = autopilotRunSearchBackendsAdaptiveKnown(searchCtx, 0, backends, 2, 8, known)
				raw = raw[:min(8, len(raw))]
				checkpoint = jx.Unmarshal(job.Checkpoint)
				checkpoint["prepared_retrieval_v"] = 1
				job.Checkpoint = jx.Marshal(checkpoint)
			} else {
				raw = autopilotRunSearchBackendsAdaptiveKnown(searchCtx, 0, backends, 3, 16, known)
			}
		}
		sourceSearchCount = len(raw) + len(postNominations)
		candidates := make([]DiscoveryCandidate, 0, len(verified)+len(postNominations)+len(raw))
		for _, group := range []struct {
			kind string
			list []DiscoveryCandidate
		}{{"verified_post", verified}, {"post_nomination", postNominations}, {"directory", raw}} {
			for _, candidate := range group.list {
				if candidate.OriginKind != "post_corpus" && (group.kind != "directory" || candidate.OriginKind != "post_search") {
					candidate.OriginKind = group.kind
				}
				candidates = append(candidates, candidate)
			}
		}
		lastSearchSourceIDs, newSourceCount = autopilotDiscoveryIdentities(candidates, known)
		sourceIdentityCountsAvailable = true
		// The other discovery path can still provide candidates when the
		// model or a public-post backend is unavailable. Preserve the error
		// for the worker diagnostics rather than treating it as a mismatch.
		if directErr != nil {
			searchErr = directErr
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := autopilotBudgetError(ctx); err != nil {
			return candidates, err
		}
		available := false
		for _, status := range statuses {
			if status == "ok" || status == "empty" {
				available = true
			}
		}
		searchOutcome = autopilotDiscoveryOutcome(enabledBackends, sourceSearchCount, directSourceCount+matchedPosts, len(statuses) > 0, available, directAttempted)
		switch searchOutcome {
		case "disabled":
			searchErr = errors.New("news_search_disabled")
		case "unavailable":
			searchErr = errors.New("search_unavailable")
		}
		return candidates, nil
	})
	if ctx.Err() != nil {
		return ctx.Err()
	}
	// Record an explicit outcome even when the source-review phase later
	// fails. These aggregate fields contain no user or source identifiers.
	autopilotRecordDiscoveryMetrics(job, sourceSearchCount, directSourceCount, enabledBackends, searchOutcome, time.Now().Unix(), statuses)
	metrics := jx.Unmarshal(job.Checkpoint)
	metrics["last_matched_publications"] = matchedPosts
	metrics["last_search_source_ids"] = lastSearchSourceIDs
	if sourceIdentityCountsAvailable {
		metrics["last_unique_source_candidates"] = len(lastSearchSourceIDs)
		metrics["last_new_source_candidates"] = newSourceCount
		metrics["last_known_source_candidates"] = len(lastSearchSourceIDs) - newSourceCount
	} else {
		// An unsuccessful snapshot cannot be reported as zero new sources.
		delete(metrics, "last_unique_source_candidates")
		delete(metrics, "last_new_source_candidates")
		delete(metrics, "last_known_source_candidates")
	}
	job.Checkpoint = jx.Marshal(metrics)
	if checkpointErr := saveAutopilotCheckpoint(ctx, a.DB, job); checkpointErr != nil {
		return checkpointErr
	}
	// A completed independent assessment is ready even if source review
	// subsequently slows down or consumes the remaining model budget.
	if job.Scope == autopilotAutoScope {
		if deliveryErr := a.deliverAutopilotDirectTopicContent(ctx, job); deliveryErr != nil {
			return deliveryErr
		}
	}
	if budgetErr := autopilotBudgetError(ctx); budgetErr != nil {
		return budgetErr
	}
	if phaseErr := a.autopilotMarkPhase(ctx, job, "review"); phaseErr != nil {
		return phaseErr
	}
	if finishErr := a.autopilotFinishReview(ctx, job, a.autopilotReviewShadowCandidates(ctx, job, 8)); finishErr != nil {
		return finishErr
	}
	if err != nil {
		return err
	}
	return searchErr
}

// A later assessment failure must not strand earlier committed results until
// the next quota window. Finishing is DB-only and retains all delivery guards.
func finishAutopilotReview(ctx context.Context, reviewErr error, finish func() error) error {
	if ctx.Err() != nil {
		return errors.Join(reviewErr, ctx.Err())
	}
	if errors.Is(reviewErr, errAutopilotLeaseLost) {
		return reviewErr
	}
	return errors.Join(reviewErr, finish())
}

func (a *App) autopilotFinishReview(ctx context.Context, job *autopilotJob, reviewErr error) error {
	return finishAutopilotReview(ctx, reviewErr, func() error {
		return a.autopilotFinishBacklog(ctx, job)
	})
}

// The shadow backlog is only a review queue: catalog projections and
// delivery exist solely in auto mode. Keeping this boundary in one
// function prevents a shadow run from failing on "invalid projection job".
func (a *App) autopilotFinishBacklog(ctx context.Context, job *autopilotJob) error {
	if job.Scope != autopilotAutoScope {
		return nil
	}
	if err := a.autopilotMarkPhase(ctx, job, "delivery_projection"); err != nil {
		return err
	}
	if err := a.reconcileAutopilotProjections(ctx, job); err != nil {
		return err
	}
	if err := a.autopilotMarkPhase(ctx, job, "delivery_content"); err != nil {
		return err
	}
	return a.deliverAutopilotTopicContent(ctx, job)
}

// The result distinguishes a broken platform from a healthy but empty
// search, and a fully disabled source search from a working post search.
// Search pauses whenever a due candidate is still waiting for a review.
// Adding up to 64 more sources before clearing the queue was starving
// already-discovered candidates and wasting the search budget.
func autopilotShouldDrainCandidateBacklog(dueCandidates int) bool {
	return dueCandidates > 0
}

// Keep ordinary discovery backpressure, but allow the direct-post path
// (and only its independently verified publishers) once per 15 minutes.
func autopilotBacklogDirectSearch(scope string, due int, lastSearch, now int64) bool {
	return scope == autopilotAutoScope && due > 0 && (lastSearch <= 0 || now-lastSearch >= 15*60)
}

// A historical audit must not suppress all new discovery for hours. The
// initial review batch still runs before every search, and real new candidates
// still take priority. Audit-only work yields to discovery every 15 minutes.
func autopilotShouldDrainReaudit(due int, lastSearch, now int64) bool {
	return due > 0 && lastSearch > 0 && now-lastSearch < 15*60
}

func autopilotDiscoveryOutcome(backends, sourceCount, directCount int, observed, available, directAttempted bool) string {
	if sourceCount+directCount > 0 {
		return "results"
	}
	if backends == 0 && !directAttempted {
		return "disabled"
	}
	if !observed {
		return "unknown"
	}
	if !available {
		return "unavailable"
	}
	return "empty"
}

// Count unique validated publisher identities across all search paths,
// rather than raw backend hits. Novelty is relative to the pre-search
// registry and exclusions of this exact topic, not approval or admission.
func autopilotDiscoveryIdentities(candidates []DiscoveryCandidate, known map[string]bool) ([]string, int) {
	ids := []string{}
	seen := map[string]bool{}
	novel := 0
	for _, candidate := range candidates {
		id, ok := autopilotCandidateID(candidate)
		if !ok || seen[id] {
			continue
		}
		seen[id] = true
		ids = append(ids, id)
		if !known[id] {
			novel++
		}
	}
	return ids, novel
}

func autopilotRecordDiscoveryMetrics(job *autopilotJob, sourceCount, directCount, backends int, outcome string, at int64, statuses map[string]string) {
	checkpoint := jx.Unmarshal(job.Checkpoint)
	if checkpoint == nil {
		checkpoint = jx.M{}
	}
	checkpoint["last_search_at"] = at
	checkpoint["last_search_outcome"] = outcome
	checkpoint["last_source_candidates"] = max(0, sourceCount)
	checkpoint["last_direct_sources"] = max(0, directCount)
	checkpoint["last_search_backends"] = max(0, backends)
	okCount, emptyCount, unavailableCount := 0, 0, 0
	for _, status := range statuses {
		switch status {
		case "ok":
			okCount++
		case "empty":
			emptyCount++
		case "unavailable":
			unavailableCount++
		}
	}
	checkpoint["last_backends_ok"] = okCount
	checkpoint["last_backends_empty"] = emptyCount
	checkpoint["last_backends_unavailable"] = unavailableCount
	job.Checkpoint = jx.Marshal(checkpoint)
}

// A backend may be queried more than once in a discovery pass. Preserve
// evidence of a successful response instead of replacing "ok" with a later
// empty or unavailable response. Unknown values never hide known failures.
func recordAutopilotBackendStatus(statuses map[string]string, backend, status string) {
	if backend == "" || statuses == nil {
		return
	}
	rank := map[string]int{"unavailable": 1, "empty": 2, "ok": 3}
	if rank[status] == 0 {
		return
	}
	if rank[status] > rank[statuses[backend]] {
		statuses[backend] = status
	}
}

// Rotate first access to the shared budget; otherwise an early backend can
// repeatedly consume every request before later platforms get a chance.
// autopilotRunSearchBackendsAdaptive rotates the starting platform on each
// pass. Once several platforms have contributed enough candidates, stop
// searching and spend the remaining budget on verifying those candidates.
// The limits are per pass, never daily; later passes can explore other sites.
func autopilotRunSearchBackendsAdaptive(ctx context.Context, turn int64, backends []func() []DiscoveryCandidate, minBackends, targetCandidates int) []DiscoveryCandidate {
	return autopilotRunSearchBackendsAdaptiveKnown(ctx, turn, backends, minBackends, targetCandidates, nil)
}

// Existing sources and explicit global exclusions are not novel discoveries.
// Scope and topic isolation are the same as for the review worker.
func (a *App) autopilotKnownSearchSources(ctx context.Context, job *autopilotJob) (map[string]bool, error) {
	rows, err := a.DB.Pool.Query(ctx, `SELECT source_id FROM source_autopilot_sources
		WHERE scope=$1 AND topic_key=$2 AND reason<>'publisher_plan_rebuild'
		UNION SELECT source_id FROM source_autopilot_overrides
		WHERE (scope=$1 OR ($1='public:shadow' AND scope='public'))
		AND topic_key=$2 AND owner_id='' AND decision='excluded'`, job.Scope, job.TopicKey)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	known := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		known[id] = true
	}
	return known, rows.Err()
}

// Global profile exclusions must not consume index or direct-review slots.
// Personal exclusions remain delivery policy, not shared discovery policy.
func (a *App) autopilotSearchExclusions(ctx context.Context, job *autopilotJob) (map[string]bool, error) {
	rows, err := a.DB.Pool.Query(ctx, `SELECT source_id FROM source_autopilot_overrides
		WHERE scope=$1 AND topic_key=$2 AND owner_id='' AND decision='excluded'`, job.Scope, job.TopicKey)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	excluded := map[string]bool{}
	for rows.Next() {
		var source string
		if err := rows.Scan(&source); err != nil {
			return nil, err
		}
		excluded[source] = true
	}
	return excluded, rows.Err()
}

func autopilotUnexcludedPosts(posts map[string][]jx.M, excluded map[string]bool) map[string][]jx.M {
	if len(excluded) == 0 {
		return posts
	}
	out := map[string][]jx.M{}
	for platform, items := range posts {
		for _, post := range items {
			author := PostSearchAuthor(post)
			if author != nil {
				if source, ok := autopilotCandidateID(*author); ok && excluded[source] {
					continue
				}
			}
			out[platform] = append(out[platform], post)
		}
	}
	return out
}

// Rediscovered publishers still supply query attribution, but must not
// satisfy the target for new sources and prevent later platforms from
// being explored. The caller supplies topic-scoped known source IDs.
func autopilotRunSearchBackendsAdaptiveKnown(ctx context.Context, turn int64, backends []func() []DiscoveryCandidate, minBackends, targetCandidates int, known map[string]bool) []DiscoveryCandidate {
	if len(backends) == 0 {
		return nil
	}
	if turn < 0 {
		turn = 0
	}
	start := int(turn % int64(len(backends)))
	var groups [][]DiscoveryCandidate
	seen := make(map[string]bool)
	productive := 0
	for i := 0; i < len(backends); i++ {
		if ctx.Err() != nil || autopilotBudgetError(ctx) != nil || autopilotSearchFetchCapReached(ctx) {
			break
		}
		group := backends[(start+i)%len(backends)]()
		groups = append(groups, group)
		before := len(seen)
		for _, candidate := range group {
			if id, ok := autopilotCandidateID(candidate); ok && !known[id] {
				seen[id] = true
			}
		}
		if len(seen) > before {
			productive++
		}
		if productive >= minBackends && len(seen) >= targetCandidates {
			break
		}
	}
	return autopilotInterleaveSearchResults(groups)
}

// Retain the best-ranked result of every backend before its tail. A large
// directory cannot monopolize the first review slots, and repeated source
// aliases do not cost another registration or review slot.
func autopilotInterleaveSearchResults(groups [][]DiscoveryCandidate) []DiscoveryCandidate {
	var out []DiscoveryCandidate
	seen := map[string]bool{}
	visitInterleaved(groups, func(candidate DiscoveryCandidate) bool {
		if id, ok := autopilotCandidateID(candidate); ok && !seen[id] {
			seen[id] = true
			out = append(out, candidate)
		}
		return true
	})
	return out
}

func autopilotRunSearchBackends(ctx context.Context, turn int64, backends []func() []DiscoveryCandidate) []DiscoveryCandidate {
	if len(backends) == 0 {
		return nil
	}
	if turn < 0 {
		turn = 0
	}
	start := int(turn % int64(len(backends)))
	var out []DiscoveryCandidate
	for i := 0; i < len(backends); i++ {
		if ctx.Err() != nil || autopilotBudgetError(ctx) != nil || autopilotSearchFetchCapReached(ctx) {
			break
		}
		out = append(out, backends[(start+i)%len(backends)]()...)
	}
	return out
}

// Find additional source candidates through recent public posts when a topic
// has weak source-search coverage. This only nominates authors: individual
// posts cannot be delivered until the source has passed probation and each
// post has been assessed by the normal public pipeline.
func autopilotCandidatesFromPosts(by map[string][]jx.M, at int64, limit int) []DiscoveryCandidate {
	return autopilotCandidatesFromPostsWithin(by, at, limit, config.ContentMaxAgeDays)
}

// Directory discovery may use older evidence to nominate a publisher,
// never to authorize delivery of that historical publication.
func autopilotCandidatesFromPostsWithin(by map[string][]jx.M, at int64, limit, days int) []DiscoveryCandidate {
	if limit <= 0 || days <= 0 {
		return nil
	}
	var out []DiscoveryCandidate
	seen := map[string]bool{}
	groups := make([][]jx.M, 0, len(by))
	for _, platform := range sortedKeys(by) {
		groups = append(groups, by[platform])
	}
	// Round-robin prevents the first platform alphabetically from consuming
	// every nomination slot. Source IDs are still deduplicated globally.
	visitInterleaved(groups, func(post jx.M) bool {
		published := jx.Int(post, "posted_at")
		if !autopilotPublicPostURL(jx.Str(post, "url"), false) ||
			published <= 0 || published > at+300 || IsPostOutdated(published, at, days) ||
			jx.Bool(post, "source_sensitive") || jx.Bool(post, "nsfw") || len(jx.ToStrs(post["safety"])) > 0 ||
			jx.Bool(post, "advertising") || PostIsAdvertisement(post) || PostSearchIsAd(post) {
			return true
		}
		candidate := PostSearchAuthor(post)
		if candidate == nil {
			return true
		}
		id, ok := autopilotCandidateID(*candidate)
		if !ok || seen[id] || !autopilotPostMatchesSource(id, post) {
			return true
		}
		seen[id] = true
		candidate.Origin = "public_post:" + jx.Str(post, "url")
		out = append(out, *candidate)
		return len(out) < limit
	})
	return out
}

// Public post backends use different term types: Mastodon searches tags,
// Lemmy searches English phrases, while VK and vc/dtf use Russian phrases.
// Without these, a bare RU term silently disables Mastodon altogether.
func autopilotPublicPostQueryPlan(query string, variants ...string) QueryPlan {
	query = strings.TrimSpace(query)
	plan := QueryPlan{RU: []string{query}}
	if query == "" {
		return plan
	}
	plan.Hashtags = hashtagsFrom([]string{query})
	if !cyrRe.MatchString(query) {
		plan.EN = []string{query}
	} else {
		// Lemmy already has a slot in the native search budget. Supply
		// one stored translation when the currently explored query is
		// Russian rather than silently skipping that backend.
		for _, raw := range variants {
			term := autopilotCleanQuery(raw)
			if term != "" && !cyrRe.MatchString(term) {
				plan.EN = []string{term}
				break
			}
		}
	}
	return plan
}

// The independent direct path can attest only recent public text. Do not
// spend all nomination slots on video, old or empty posts that staging
// would immediately discard. Media discovery retains its separate path.
// Rotate the bounded inspection window so stable result lists still expose
// later authors after the first batch has been classified.
func autopilotAssessablePostCandidates(by map[string][]jx.M, at int64, limit int, turn int64) ([]DiscoveryCandidate, map[string][]jx.M) {
	return autopilotAssessablePostCandidatesWith(by, at, limit, turn, autopilotSafePostHints)
}

func autopilotAssessablePostCandidatesWith(by map[string][]jx.M, at int64, limit int, turn int64, filter func(string, []jx.M, int64) []jx.M) ([]DiscoveryCandidate, map[string][]jx.M) {
	if limit <= 0 {
		return nil, nil
	}
	filtered := map[string][]jx.M{}
	bySource := map[string][]jx.M{}
	seenBySource := map[string]map[string]bool{}
	total := 0
	for _, platform := range sortedKeys(by) {
		for _, post := range by[platform] {
			candidate := PostSearchAuthor(post)
			if candidate == nil {
				continue
			}
			source, ok := autopilotCandidateID(*candidate)
			if !ok {
				continue
			}
			safe := filter(source, []jx.M{post}, at)
			if len(safe) != 1 {
				continue
			}
			filtered[platform] = append(filtered[platform], safe[0])
			// Deduplicate the full bounded backend response before applying
			// the per-source window. Otherwise the fifth and later posts
			// of a stable listing never get an independent assessment.
			key := CandidatePostKey(safe[0])
			seen := seenBySource[source]
			if seen == nil {
				seen = map[string]bool{}
				seenBySource[source] = seen
			}
			if !seen[key] {
				seen[key] = true
				bySource[source] = append(bySource[source], safe[0])
			}
			total++
		}
	}
	for source, items := range bySource {
		offset := 0
		if len(items) > autopilotPostHintLimit {
			offset = int(max(int64(0), turn) % int64(len(items)))
		}
		window := make([]jx.M, 0, min(len(items), autopilotPostHintLimit))
		for i := 0; i < min(len(items), autopilotPostHintLimit); i++ {
			window = append(window, jx.Copy(items[(offset+i)%len(items)]))
		}
		bySource[source] = window
	}
	all := autopilotCandidatesFromPosts(filtered, at, total)
	if len(all) <= limit {
		return all, bySource
	}
	offset := int(max(int64(0), turn) % int64(len(all)))
	selected := make([]DiscoveryCandidate, 0, limit)
	for i := 0; i < limit; i++ {
		selected = append(selected, all[(offset+i)%len(all)])
	}
	return selected, bySource
}

// A recent public article with media may identify a relevant publisher
// even though it cannot enter the independent text assessment path.
// Require the query to appear in the article itself, not just the source
// title, and leave source admission to the regular unbiased feed review.
func autopilotPostSearchNominations(by map[string][]jx.M, query string, at int64, limit int, direct map[string][]jx.M) []DiscoveryCandidate {
	if strings.TrimSpace(query) == "" || limit <= 0 {
		return nil
	}
	filtered := map[string][]jx.M{}
	for _, platform := range sortedKeys(by) {
		for _, post := range by[platform] {
			if !queryPhraseHit(jx.Str(post, "title")+" "+AnalysisText(post), query) {
				continue
			}
			author := PostSearchAuthor(post)
			if author == nil {
				continue
			}
			id, ok := autopilotCandidateID(*author)
			if !ok || len(direct[id]) > 0 {
				// A source with assessable text must earn a nomination
				// through independent admission, not this media fallback.
				continue
			}
			filtered[platform] = append(filtered[platform], post)
		}
	}
	return autopilotCandidatesFromPosts(filtered, at, limit)
}

func (a *App) autopilotSearchPublicationPosts(ctx context.Context, job *autopilotJob, query string, statuses map[string]string) (map[string][]jx.M, error) {
	u := a.User(ctx, "", nil)
	var variants []string
	for _, term := range a.autopilotIndexVariants(job, query) {
		if !a.TopicIsRestricted(term) {
			variants = append(variants, term)
		}
	}
	plan := autopilotPublicPostQueryPlan(query, variants...)
	// The public worker has no personal Telegram or VK login. Run the
	// independent public adapters together, with one common deadline.
	only := map[string]bool{"vc/dtf": true, "Lemmy": true, "Mastodon": true, "Rutube": true}
	backends := u.selectedSearchBackends(only)
	if a.TBool("search_bluesky") {
		// Track actual visits per query; a global turn divisible by the
		// directory length would repeatedly inspect the same authors.
		checkpoint := jx.Unmarshal(job.Checkpoint)
		if checkpoint == nil {
			checkpoint = jx.M{}
		}
		turns := jx.Map(checkpoint, "bluesky_query_turns")
		if turns == nil || len(turns) >= 64 && !jx.Has(turns, query) {
			turns = jx.M{}
		}
		turn := max(int64(0), jx.Int(turns, query))
		turns[query] = turn + 1
		checkpoint["bluesky_query_turns"] = turns
		job.Checkpoint = jx.Marshal(checkpoint)
		backends = append(backends, SearchBackend{
			Name: "bluesky", Platform: "bluesky",
			Terms: func(QueryPlan) []string { return []string{query} },
			Search: func(worker *U, q string, _ int) ([]jx.M, bool, error) {
				// Return any complete author-feed observations before the
				// overall deadline. The local cap is within the existing
				// 30-fetch post-discovery cap, not an extra allowance.
				routeCtx, cancel := context.WithTimeout(worker.Ctx, 20*time.Second)
				defer cancel()
				routeCtx = withAutopilotSearchFetchCap(routeCtx, 8)
				posts, err := a.User(routeCtx, "", nil).autopilotSearchBlueskyPosts(q, turn)
				return posts, false, err
			},
		})
	}
	posts, _, observed := u.searchEngineRunBackends(plan, 0, 25*time.Second, backends,
		func(worker *U, b SearchBackend, q string, page int) ([]jx.M, string) {
			if b.Name != "bluesky" {
				return worker.searchBackendCall(b, q, page)
			}
			// A generic one-hour result cache would defeat actor rotation.
			posts, _, err := b.Search(worker, q, page)
			return posts, searchBackendResultStatus(b.Name, posts, err)
		})
	for backend, status := range observed {
		recordAutopilotBackendStatus(statuses, "posts:"+backend, status)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := autopilotBudgetError(ctx); err != nil {
		return nil, err
	}
	return posts, nil
}

func (a *App) autopilotFindSourcesFromPosts(ctx context.Context, job *autopilotJob, query string, limit int, statuses map[string]string) ([]DiscoveryCandidate, []DiscoveryCandidate, []autopilotDirectCandidate, error) {
	if job == nil || job.Scope != autopilotAutoScope || job.Kind != autopilotAutoKind || strings.TrimSpace(query) == "" || limit <= 0 || ctx.Err() != nil || autopilotBudgetError(ctx) != nil {
		return nil, nil, nil, autopilotBudgetError(ctx)
	}
	u := a.User(ctx, "", nil)
	posts, err := a.autopilotSearchPublicationPosts(ctx, job, query, statuses)
	if err != nil {
		return nil, nil, nil, err
	}
	// Reuse existing public publications as direct assessment candidates,
	// including when the external search returned no results. An index hit
	// still must pass the same independent editorial and author checks.
	if posts == nil {
		posts = map[string][]jx.M{}
	}
	cached, err := a.autopilotCachedDiscoveryPosts(ctx, job)
	if err != nil {
		return nil, nil, nil, err
	}
	// A recently read publisher is a source of independent post
	// candidates, not an already approved source or a new network pass.
	cachedCount := 0
	for platform, items := range cached {
		if len(items) > 0 {
			posts[platform] = append(posts[platform], items...)
			cachedCount += len(items)
		}
	}
	stats := jx.Unmarshal(job.Checkpoint)
	if stats == nil {
		stats = jx.M{}
	}
	stats["last_cached_feed_posts"] = cachedCount
	job.Checkpoint = jx.Marshal(stats)
	excluded, err := a.autopilotSearchExclusions(ctx, job)
	if err != nil {
		return nil, nil, nil, err
	}
	if !a.TopicIsRestricted(job.Topic) {
		indexed := u.searchPublicInventory(job.Topic, func(source string) bool { return !excluded[source] }, a.autopilotIndexVariants(job, query)...)
		for platform, items := range indexed {
			posts[platform] = append(posts[platform], items...)
		}
	}
	if ctx.Err() != nil {
		return nil, nil, nil, ctx.Err()
	}
	return a.autopilotPrepareDirectCandidates(ctx, job, posts, query, limit, jx.Int(jx.Unmarshal(job.Checkpoint), "query_turn"), excluded)
}

// Shared staging logic for network discovery and cache-only backlog recovery.
func (a *App) autopilotPrepareDirectCandidates(ctx context.Context, job *autopilotJob, posts map[string][]jx.M, query string, limit int, turn int64, excluded map[string]bool) ([]DiscoveryCandidate, []DiscoveryCandidate, []autopilotDirectCandidate, error) {
	if job.Scope == autopilotAutoScope && IsPreparedTopic(job.Topic) {
		recovered, err := a.postsFromReplannedPublishers(ctx, job)
		if err != nil {
			return nil, nil, nil, err
		}
		for platform, items := range posts {
			recovered[platform] = append(recovered[platform], items...)
		}
		posts = recovered
	}
	posts = autopilotUnexcludedPosts(posts, excluded)
	// Rank the post candidates before the small per-source assessment windows
	// are selected. Feed reviews used to qualify an author keep their own sample.
	if a.publisherEncoder != nil && len(posts) > 0 {
		intent := job.Topic
		if p := preparedTopicByTitle(job.Topic); p != nil && contains(p.Queries, query) {
			intent = publisherRetrievalQuery(job.Topic, query)
		}
		ranked := make(map[string][]jx.M, len(posts))
		u := a.User(ctx, "", nil)
		for _, platform := range sortedKeys(posts) {
			items := append([]jx.M(nil), posts[platform]...)
			u.rankCollectorPostWindow(items, intent, 64/len(posts))
			ranked[platform] = items
		}
		posts = ranked
	}
	at := time.Now().Unix()
	candidates, bySource := autopilotAssessablePostCandidates(posts, at, limit, turn)
	nominations := autopilotPostSearchNominations(posts, query, at, min(8, limit), bySource)
	// Stage only actually assessable posts tied to the selected authors.
	// The model still evaluates at most autopilotDirectMaxPerRun posts.
	for _, candidate := range candidates {
		source, ok := autopilotCandidateID(candidate)
		if !ok {
			continue
		}
		if err := a.autopilotStagePublicPosts(ctx, job, source, bySource[source]); err != nil {
			return candidates, nominations, nil, err
		}
	}
	// Images have their own bounded, fair window and do not crowd out text.
	imageAuthors, imageBySource := autopilotAssessablePostCandidatesWith(posts, at, limit, turn, autopilotSafeDirectImageHints)
	images := autopilotInterleaveDirectPosts(imageAuthors, func(source string) []jx.M { return imageBySource[source] }, limit*autopilotPostHintLimit)
	if len(images) > 1 {
		offset := int(turn % int64(len(images)))
		if offset < 0 {
			offset += len(images)
		}
		images = append(append([]autopilotDirectCandidate(nil), images[offset:]...), images[:offset]...)
	}
	complexAuthors, complexBySource := autopilotAssessablePostCandidatesWith(posts, at, limit, turn, autopilotSafeDirectComplexHints)
	complex := autopilotInterleaveDirectPosts(complexAuthors, func(source string) []jx.M { return complexBySource[source] }, limit*autopilotPostHintLimit)
	if len(complex) > 1 {
		offset := int(max(int64(0), turn) % int64(len(complex)))
		complex = append(append([]autopilotDirectCandidate(nil), complex[offset:]...), complex[:offset]...)
	}
	return autopilotInterleaveSearchResults([][]DiscoveryCandidate{candidates, imageAuthors, complexAuthors}), nominations, append(images, complex...), nil
}

// A verified post is a reason to inspect an author, not to approve its
// source. The direct-results table contains only completed admission
// decisions, scoped to this public topic and the current review policy.
func (a *App) autopilotVerifiedDirectSources(ctx context.Context, job *autopilotJob, candidates []DiscoveryCandidate) ([]DiscoveryCandidate, error) {
	if len(candidates) == 0 || job == nil || IsPreparedTopic(job.Topic) {
		return nil, nil
	}
	ids := make([]string, 0, len(candidates))
	for _, candidate := range candidates {
		if id, ok := autopilotCandidateID(candidate); ok {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := a.DB.Pool.Query(ctx, `SELECT DISTINCT source_id FROM source_autopilot_direct_results r
		WHERE scope=$1 AND topic_key=$2 AND source_id=ANY($3::text[])
		AND policy_version=$4 AND published_at >= $5 AND assessed_at >= $5 AND `+autopilotCurrentDirectRevisionSQL,
		job.Scope, job.TopicKey, ids, TopicProfileVersion, time.Now().Add(-autopilotDirectMaxAge).Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	verified := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		verified[id] = true
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return autopilotFilterVerifiedDirectSources(candidates, verified), nil
}

func autopilotFilterVerifiedDirectSources(candidates []DiscoveryCandidate, verified map[string]bool) []DiscoveryCandidate {
	var out []DiscoveryCandidate
	seen := map[string]bool{}
	for _, candidate := range candidates {
		id, ok := autopilotCandidateID(candidate)
		if ok && verified[id] && !seen[id] {
			out = append(out, candidate)
			seen[id] = true
		}
	}
	return out
}

func (a *App) autopilotShadowSearchWith(ctx context.Context, job *autopilotJob, find func(context.Context) ([]DiscoveryCandidate, error)) error {
	if !validAutopilotPublicJob(job) || find == nil {
		return errors.New("invalid public topic job")
	}
	candidates, findErr := find(ctx)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	seen := map[string]bool{}
	at := time.Now()
	for _, candidate := range candidates {
		sourceID, ok := autopilotCandidateID(candidate)
		if !ok || seen[sourceID] {
			continue
		}
		seen[sourceID] = true
		origin := candidate.OriginKind
		switch origin {
		case "verified_post", "post_nomination", "post_search", "directory", "post_corpus":
		default:
			origin = "unknown"
		}
		metadata := jx.M{"search_rank": len(seen), "discovery_origin": origin, "search_query": job.SearchQuery}
		if origin == "post_corpus" {
			for _, key := range []string{"publisher_retrieval_v", "publisher_score", "publisher_matching_posts", "publisher_recent_posts", "publisher_matching_urls", "publisher_direct_matching_urls", "publisher_retrieval_reason"} {
				metadata[key] = candidate.Info[key]
			}
		}
		if IsPreparedTopic(job.Topic) {
			metadata["retrieval_query"] = trimRunes(jx.Str(candidate.Info, "retrieval_query"), 100)
			metadata["retrieval_backend"] = trimRunes(jx.Str(candidate.Info, "retrieval_backend"), 40)
		}
		// Keep the retrieval explanation available for audits. A truncated
		// search snippet is never a full post or admission evidence.
		if candidate.Platform == PlatformTelegram && origin == "post_search" {
			metadata["search_post_url"] = trimRunes(jx.Str(candidate.Info, "search_post_url"), 300)
			metadata["search_snippet"] = trimRunes(jx.Str(candidate.Info, "search_snippet"), 600)
			metadata["search_matching_posts"] = min(20, jx.Int(candidate.Info, "search_matching_posts"))
		}
		evidence := jx.Marshal(metadata)
		if err := registerAutopilotCandidateWithEvidence(ctx, a.DB, job, sourceID, "discovered", evidence, at); err != nil {
			return err
		}
		if err := recordAutopilotQuerySource(ctx, a, job, sourceID); err != nil {
			return err
		}
	}
	return findErr
}

// Prepared collections replenish known publishers before expanding discovery.
// Wait for finite pending batches, not for hypothetical future publications.
// Exhausted known inventory must immediately allow exploration again.
func autopilotPreparedSupplyFirst(topic string, pending int, lastSearch, at int64) bool {
	return IsPreparedTopic(topic) && pending > 0 && lastSearch > 0 && at >= lastSearch && at-lastSearch < int64(6*time.Hour/time.Second)
}
