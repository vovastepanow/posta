package posta

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"posta/internal/jx"
)

// Independent public post assessments are not a vote for their source.
// They are delivered only to opt-in auto subscribers, with every owner
// restriction, content filter and repeat guard rechecked transactionally.
const autopilotDirectMaxPerRun = 6
const autopilotDirectMaxAge = 48 * time.Hour

func autopilotDirectSeenKey(topicKey, source, postHash string, revision ...string) string {
	return "autopilot:direct_seen:" + strconv.Itoa(TopicProfileVersion) + ":" + topicKey + ":" + repeatDigest(source+":"+postHash+":"+strings.Join(revision, ":"))
}

func autopilotDirectPostEligible(u *U, source, topic string, post, analysis jx.M, at int64) bool {
	if u == nil || u.LLM == nil || post == nil || analysis == nil ||
		!autopilotPostMatchesSource(source, post) ||
		!autopilotDirectPostProof(source, post, analysis, at) ||
		jx.Bool(analysis, "tags_classification_pending") ||
		jx.Str(analysis, "model") == "" || u.analysisPrivate(topic, post) ||
		len(contentSafetyLabels(analysis["tags"])) > 0 {
		return false
	}
	if _, ok := analysis["advertising"].(bool); !ok {
		return false
	}
	return u.contentAdmissionReason(analysis, post, topic, AnalysisText(post)) == ""
}

func (a *App) saveAutopilotDirectResult(ctx context.Context, job *autopilotJob, source string, post, analysis jx.M) (bool, error) {
	if job == nil || job.Scope != autopilotAutoScope || job.Kind != autopilotAutoKind || PostItemHasMedia(post) {
		return false, nil
	}
	u := a.User(ctx, "", nil)
	if !autopilotDirectPostEligible(u, source, job.Topic, post, analysis, time.Now().Unix()) {
		return false, nil
	}
	return a.persistAutopilotDirectResult(ctx, job, source, post, post, analysis, nil)
}

// Preserve the raw public observation separately from the verified display
// snapshot. Only the leased worker can attach newly analyzed public bytes.
func (a *App) persistAutopilotDirectResult(ctx context.Context, job *autopilotJob, source string, input, post, analysis jx.M, writeMedia func() error, neutralObservation ...string) (bool, error) {
	saved := false
	err := withAutopilotLease(ctx, a.DB, job, func(tx pgx.Tx) error {
		if err := ensureAutopilotShadowDemand(ctx, tx, job); err != nil {
			return err
		}
		if err := lockAutopilotSource(ctx, tx, job.Scope, job.TopicKey, source); err != nil {
			return err
		}
		var excluded bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM source_autopilot_overrides
			WHERE scope='public' AND topic_key=$1 AND source_id=$2 AND owner_id='' AND decision='excluded')`,
			job.TopicKey, source).Scan(&excluded); err != nil || excluded {
			return err
		}
		revision, err := autopilotInputRevision(ctx, tx, input)
		if err != nil {
			return err
		}
		originalRepresentation := autopilotDirectOriginalRepresentation(input, post, analysis)
		if originalRepresentation == nil {
			return nil
		}
		verifiedRevision, err := autopilotInputRevision(ctx, tx, originalRepresentation)
		if err != nil || verifiedRevision != revision || CandidatePostKey(input) != CandidatePostKey(post) {
			return err
		}
		if err := storeAssessedPublicPost(ctx, tx, source, input); err != nil {
			return err
		}
		current, err := autopilotPublicRevisionCurrent(ctx, tx, source, CandidatePostKey(input), revision, true)
		if err != nil || !current {
			return err
		}
		if writeMedia != nil {
			if err := writeMedia(); err != nil {
				return err
			}
		}
		// No source promotion: this is a single independently accepted item.
		tag, err := tx.Exec(ctx, `INSERT INTO source_autopilot_direct_results
			(scope,topic_key,source_id,post_hash,post,analysis,published_at,assessed_at,policy_version,input_revision)
			VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)
			ON CONFLICT(scope,topic_key,source_id,post_hash) DO UPDATE SET
			post=EXCLUDED.post,analysis=EXCLUDED.analysis,published_at=EXCLUDED.published_at,
			assessed_at=EXCLUDED.assessed_at,policy_version=EXCLUDED.policy_version,input_revision=EXCLUDED.input_revision
			WHERE source_autopilot_direct_results.policy_version<>EXCLUDED.policy_version
			   OR source_autopilot_direct_results.assessed_at < EXCLUDED.assessed_at - 172800
			   OR COALESCE(NULLIF(source_autopilot_direct_results.input_revision,''),posta_autopilot_input_revision(source_autopilot_direct_results.post))<>EXCLUDED.input_revision
			   OR EXCLUDED.analysis @> '{"media_evidence_complete":true}'`,
			job.Scope, job.TopicKey, source, repeatDigest(CandidatePostKey(post)), jx.Marshal(post),
			jx.Marshal(analysis), jx.Int(post, "posted_at"), time.Now().Unix(), TopicProfileVersion, revision)
		saved = err == nil && tag.RowsAffected() == 1
		if saved && len(neutralObservation) == 1 && strings.TrimSpace(neutralObservation[0]) != "" {
			// This is an independently validated, topic-neutral description,
			// not the editorial model's relevance explanation. Do not replace
			// a description already indexed for this exact input revision.
			_, err = tx.Exec(ctx, `INSERT INTO public_post_media_observations(source_key,post_key,description,observed_at)
				VALUES($1,$2,$3,$4) ON CONFLICT(source_key,post_key) DO NOTHING`,
				source, CandidatePostKey(input), trimRunes(neutralObservation[0], 12000), now())
		}
		return err
	})
	return saved && err == nil, err
}

// All direct discovery lanes use the same revision, privacy, source
// exclusion and existing-proof checks before spending a model request.
func (a *App) directCandidateRevision(ctx context.Context, u *U, job *autopilotJob, source string, post jx.M) (string, bool, error) {
	if u.analysisPrivate(job.Topic, post) || a.publicContentExcluded(post) {
		return "", false, nil
	}
	key := CandidatePostKey(post)
	if key == "" {
		return "", false, nil
	}
	revision, err := autopilotInputRevision(ctx, a.DB.Pool, post)
	if err != nil {
		return "", false, err
	}
	var skip bool
	err = a.DB.Pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM source_autopilot_overrides
		WHERE scope='public' AND topic_key=$1 AND source_id=$2 AND owner_id='' AND decision='excluded')
		OR EXISTS(SELECT 1 FROM public_posts p WHERE source_key=$2 AND post_key=$3 AND NOT
		(posta_autopilot_input_revision(p.data)=$4 AND `+publicEmbeddingSafeSQL+`))`,
		job.TopicKey, source, key, revision).Scan(&skip)
	if err != nil || skip {
		return "", false, err
	}
	ready, err := a.autopilotFeedResultReady(ctx, job, source, post, revision)
	if err != nil || ready {
		return "", false, err
	}
	var raw, proof []byte
	err = a.DB.Pool.QueryRow(ctx, `SELECT post,analysis FROM source_autopilot_direct_results r
		WHERE scope=$1 AND topic_key=$2 AND source_id=$3 AND post_hash=$4 AND policy_version=$5
		AND assessed_at >= $6 AND `+autopilotDirectRevisionSQL+`=$7`,
		job.Scope, job.TopicKey, source, repeatDigest(key), TopicProfileVersion,
		time.Now().Add(-autopilotDirectMaxAge).Unix(), revision).Scan(&raw, &proof)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return "", false, err
	}
	if err == nil {
		p, v := jx.Unmarshal(raw), jx.Unmarshal(proof)
		if autopilotDirectPostEligible(u, source, job.Topic, p, v, time.Now().Unix()) &&
			autopilotSavedMediaReady(p, v, a.MediaExisting) {
			return "", false, nil
		}
	}
	return revision, true, nil
}

type autopilotDirectCandidate struct {
	source string
	post   jx.M
}

// Assess one post per source before taking a second. A prolific author
// must not consume the entire model budget while other public sources
// remain untested. The same post cannot be selected twice.
func autopilotInterleaveDirectPosts(candidates []DiscoveryCandidate, pending func(string) []jx.M, limit int) []autopilotDirectCandidate {
	if limit <= 0 {
		return nil
	}
	sources := make([]string, 0, len(candidates))
	postsBySource := map[string][]jx.M{}
	for _, candidate := range candidates {
		source, ok := autopilotCandidateID(candidate)
		if !ok {
			continue
		}
		if _, exists := postsBySource[source]; exists {
			continue
		}
		postsBySource[source] = pending(source)
		sources = append(sources, source)
	}
	selected := make([]autopilotDirectCandidate, 0, limit)
	seen := map[string]bool{}
	for round := 0; len(selected) < limit; round++ {
		more := false
		for _, source := range sources {
			posts := postsBySource[source]
			if round >= len(posts) {
				continue
			}
			more = true
			post := posts[round]
			key := CandidatePostKey(post)
			if key == "" || seen[key] {
				continue
			}
			seen[key] = true
			selected = append(selected, autopilotDirectCandidate{source: source, post: post})
			if len(selected) == limit {
				break
			}
		}
		if !more {
			break
		}
	}
	return selected
}

// Run only with the public worker's leased context. Read independently found
// posts from the bounded, expiring staging queue. Never use personal accounts,
// source histories, or any cached private user content for model evidence.
func (a *App) autopilotAssessDirectPosts(ctx context.Context, job *autopilotJob, candidates []DiscoveryCandidate) error {
	if job == nil || job.Scope != autopilotAutoScope || job.Kind != autopilotAutoKind {
		return nil
	}
	u := a.User(ctx, "", nil)
	if u.LLM == nil {
		return nil
	}
	return a.autopilotAssessDirectPostsWith(ctx, job, candidates, func(texts []string) ([]Analysis, error) {
		return u.AnalyzeTextBatch(texts, job.Topic, EmptyHistory())
	})
}

// Injecting only the model boundary lets PostgreSQL tests execute the entire
// public staging -> assessment -> delivery path without external AI services.
func (a *App) autopilotAssessDirectPostsWith(ctx context.Context, job *autopilotJob, candidates []DiscoveryCandidate, analyze func([]string) ([]Analysis, error)) error {
	if job == nil || job.Scope != autopilotAutoScope || job.Kind != autopilotAutoKind || len(candidates) == 0 || analyze == nil {
		return nil
	}
	u := a.User(ctx, "", nil)
	if u.LLM == nil {
		return nil
	}
	var posts []jx.M
	var texts, sources, revisions []string
	// Inspect all bounded staged hints before giving up; cached rejections
	// and prior successes do not consume any of the six model slots.
	scanLimit := min(len(candidates), autopilotDirectMaxPerRun*autopilotPostHintLimit) * autopilotPostHintLimit
	for _, candidate := range autopilotInterleaveDirectPosts(candidates, func(source string) []jx.M {
		return a.autopilotPendingPublicPosts(ctx, job, source)
	}, scanLimit) {
		if len(posts) == autopilotDirectMaxPerRun {
			break
		}
		post, source := candidate.post, candidate.source
		postHash := repeatDigest(CandidatePostKey(post))
		revision, eligible, err := a.directCandidateRevision(ctx, u, job, source, post)
		if err != nil {
			return err
		}
		if !eligible {
			continue
		}
		var assessed bool
		if a.KVGet(ctx, autopilotDirectSeenKey(job.TopicKey, source, postHash, revision), &assessed) && assessed {
			continue
		}
		// The same complete text and exact intent may already have a
		// feed verdict. Only completed negatives are reused here; a
		// positive without a saved result still needs repair/assessment.
		if exists, eligible, err := a.autopilotCachedPostEvidence(ctx, job, source, postHash, post); err != nil {
			return err
		} else if exists && !eligible {
			continue
		}
		posts = append(posts, post)
		texts = append(texts, AnalysisText(post))
		sources = append(sources, source)
		revisions = append(revisions, revision)
	}
	if len(posts) == 0 {
		return nil
	}
	analyses, err := analyze(texts)
	if err != nil {
		return err
	}
	if err := autopilotBudgetError(ctx); err != nil {
		return err
	}
	accepted, rejected := 0, 0
	for i, post := range posts {
		if err := ctx.Err(); err != nil {
			return err
		}
		if i >= len(analyses) || analyses[i] == nil || jx.Bool(analyses[i], "tags_classification_pending") {
			// Incomplete model results remain eligible for retry.
			continue
		}
		if _, ok := analyses[i]["advertising"].(bool); !ok || jx.Str(analyses[i], "model") == "" || !validModelPercent(analyses[i]["relevance"]) {
			// Do not cache a transient schema or model failure as a rejection.
			continue
		}
		eligible := autopilotDirectPostEligible(u, sources[i], job.Topic, post, analyses[i], time.Now().Unix())
		if eligible {
			saved, err := a.saveAutopilotDirectResult(ctx, job, sources[i], post, analyses[i])
			if err != nil {
				return err
			}
			if !saved {
				// A changed revision, exclusion or concurrent save is not
				// proof that this assessment was accepted or rejected.
				continue
			}
			accepted++
		} else {
			rejected++
		}
		// A fully classified rejection should not consume another model
		// request on every discovery cycle. Keys are topic/policy scoped.
		key := autopilotDirectSeenKey(job.TopicKey, sources[i], repeatDigest(CandidatePostKey(post)), revisions[i])
		if err := a.KVSet(contextWithAutopilotLease(ctx, job), key, true, autopilotDirectMaxAge); err != nil {
			return err
		}
	}
	return a.recordAutopilotDirectCounts(ctx, job, accepted, rejected)
}

func (a *App) recordAutopilotDirectCounts(ctx context.Context, job *autopilotJob, accepted, rejected int) error {
	if accepted+rejected > 0 {
		checkpoint := jx.Unmarshal(job.Checkpoint)
		if checkpoint == nil {
			checkpoint = jx.M{}
		}
		checkpoint["direct_reviewed_total"] = jx.Int(checkpoint, "direct_reviewed_total") + int64(accepted+rejected)
		checkpoint["direct_accepted_total"] = jx.Int(checkpoint, "direct_accepted_total") + int64(accepted)
		checkpoint["direct_rejected_total"] = jx.Int(checkpoint, "direct_rejected_total") + int64(rejected)
		job.Checkpoint = jx.Marshal(checkpoint)
		if err := saveAutopilotCheckpoint(ctx, a.DB, job); err != nil {
			return err
		}
	}
	return nil
}
