package posta

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"posta/internal/config"
	"posta/internal/db"
	"posta/internal/jx"
)

// Use the same canonical PostgreSQL digest at save, retrieval and delivery.
func autopilotInputRevision(ctx context.Context, q db.Querier, post jx.M) (string, error) {
	var revision string
	err := q.QueryRow(ctx, `SELECT posta_autopilot_input_revision($1::jsonb)`, jx.Marshal(post)).Scan(&revision)
	return revision, err
}

// Lock the actual public observation against edits until the leased save or
// pool transaction completes. Feed-only sources may not yet be in the index.
func autopilotPublicRevisionCurrent(ctx context.Context, tx pgx.Tx, source, key, revision string, required bool) (bool, error) {
	var current bool
	err := tx.QueryRow(ctx, `SELECT posta_autopilot_input_revision(p.data)=$3 AND `+publicEmbeddingSafeSQL+`
		FROM public_posts p WHERE source_key=$1 AND post_key=$2 FOR SHARE`, source, key, revision).Scan(&current)
	if errors.Is(err, pgx.ErrNoRows) {
		return !required, nil
	}
	return current, err
}

// A public index observation, when present, supersedes an earlier feed-only
// verdict. Direct discovery always requires a current indexed observation.
const autopilotCurrentContentRevisionSQL = `NOT EXISTS (
	SELECT 1 FROM public_posts p WHERE p.source_key=r.source_id
	AND posta_public_post_hash(p.post_key)=r.post_hash
	AND NOT (posta_autopilot_input_revision(p.data)=r.input_revision AND ` + publicEmbeddingSafeSQL + `))`

const autopilotCurrentEvidenceRevisionSQL = `NOT EXISTS (
	SELECT 1 FROM public_posts p WHERE p.source_key=e.source_id
	AND posta_public_post_hash(p.post_key)=e.post_hash
	AND NOT (posta_autopilot_input_revision(p.data)=e.input_revision AND ` + publicEmbeddingSafeSQL + `))`

func (a *App) autopilotCachedPostEvidence(ctx context.Context, job *autopilotJob, source, hash string, post jx.M) (bool, bool, error) {
	var eligible bool
	err := a.DB.Pool.QueryRow(ctx, `SELECT eligible FROM source_autopilot_post_evidence e
		WHERE scope=$1 AND topic_key=$2 AND source_id=$3 AND post_hash=$4 AND policy_version=$5
		AND input_revision=posta_autopilot_input_revision($6::jsonb)
		AND observed_at >= `+autopilotFullRecheckEpochSQL+` AND `+autopilotCurrentEvidenceRevisionSQL,
		job.Scope, job.TopicKey, source, hash, TopicProfileVersion, jx.Marshal(post)).Scan(&eligible)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, false, nil
	}
	return err == nil, eligible, err
}

// Compatibility for older writers and fixture inserts that omit the new
// column. New direct assessments always bind the original explicitly.
const autopilotDirectRevisionSQL = `COALESCE(NULLIF(r.input_revision,''),posta_autopilot_input_revision(r.post))`

const autopilotCurrentDirectRevisionSQL = `EXISTS (
	SELECT 1 FROM public_posts p WHERE p.source_key=r.source_id
	AND posta_public_post_hash(p.post_key)=r.post_hash
	AND posta_autopilot_input_revision(p.data)=` + autopilotDirectRevisionSQL + `
	AND ` + publicEmbeddingSafeSQL + `)`

// A publisher-plan rebuild changes the author queue, not the contents of
// an individual publication. Only an indexed, unchanged positive observation
// can stand on its own. Explicit rechecks and newer negative evidence win.
const independentFeedResultSQL = `(s.state='candidate' AND s.reason='publisher_plan_rebuild'
 AND ` + autopilotCurrentDirectRevisionSQL + `
 AND NOT EXISTS(SELECT 1 FROM source_autopilot_post_evidence e WHERE e.scope=r.scope AND e.topic_key=r.topic_key
 AND e.source_id=r.source_id AND e.post_hash=r.post_hash AND e.policy_version=r.policy_version
 AND e.input_revision=r.input_revision AND NOT e.eligible AND e.observed_at>=r.assessed_at)
 AND NOT EXISTS(SELECT 1 FROM source_autopilot_decisions d WHERE d.scope=r.scope AND d.topic_key=r.topic_key
 AND d.source_id=r.source_id AND d.reason='publisher_plan_rebuild' AND (d.evidence->>'full_recheck_at')::bigint>r.assessed_at))`

const deliverableFeedSourceSQL = `(s.state IN ('probation','active') OR ` + independentFeedResultSQL + `)`

func autopilotDeliveryRevisionCurrent(ctx context.Context, tx pgx.Tx, job *autopilotJob, guard autopilotDeliveryGuard) error {
	key := CandidatePostKey(guard.post)
	if key == "" || !autopilotMediaEvidenceComplete(guard.post, guard.analysis) {
		return errAutopilotSourceChanged
	}
	var revision string
	var err error
	if guard.direct {
		err = tx.QueryRow(ctx, `SELECT `+autopilotDirectRevisionSQL+` FROM source_autopilot_direct_results r
			WHERE r.scope=$1 AND r.topic_key=$2 AND r.source_id=$3 AND r.post_hash=$4
			AND r.policy_version=$5 AND r.published_at >= $6 AND r.assessed_at >= $6
			AND r.post=$7::jsonb AND r.analysis=$8::jsonb FOR SHARE`,
			job.Scope, job.TopicKey, guard.source, repeatDigest(key), TopicProfileVersion,
			time.Now().Add(-autopilotDirectMaxAge).Unix(), jx.Marshal(guard.post), jx.Marshal(guard.analysis)).Scan(&revision)
	} else {
		err = tx.QueryRow(ctx, `SELECT input_revision FROM source_autopilot_content_results
			WHERE scope=$1 AND topic_key=$2 AND source_id=$3 AND post_hash=$4
			AND policy_version=$5 AND published_at >= $6 AND post=$7::jsonb AND analysis=$8::jsonb
			AND assessed_at >= `+autopilotFullRecheckEpochSQL+` FOR SHARE`,
			job.Scope, job.TopicKey, guard.source, repeatDigest(key), TopicProfileVersion,
			time.Now().Add(-time.Duration(config.ContentMaxAgeDays)*24*time.Hour).Unix(),
			jx.Marshal(guard.post), jx.Marshal(guard.analysis)).Scan(&revision)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return errAutopilotSourceChanged
	}
	if err != nil {
		return err
	}
	current, err := autopilotPublicRevisionCurrent(ctx, tx, guard.source, key, revision, guard.direct || guard.independentFeed)
	if err != nil {
		return err
	}
	if !current {
		return errAutopilotSourceChanged
	}
	return nil
}

// A fresh public feed may supersede an earlier independently indexed post.
// Only refresh existing index rows: a source trial cannot publish unreviewed
// material into the shared search inventory.
func (a *App) autopilotObserveFeedRevisions(ctx context.Context, job *autopilotJob, source string, posts []jx.M, at int64) error {
	return withAutopilotLease(ctx, a.DB, job, func(tx pgx.Tx) error {
		if err := ensureAutopilotShadowDemand(ctx, tx, job); err != nil {
			return err
		}
		if err := lockAutopilotSource(ctx, tx, job.Scope, job.TopicKey, source); err != nil {
			return err
		}
		for _, post := range posts {
			key := CandidatePostKey(post)
			if key == "" || !autopilotPostMatchesSource(source, post) || !autopilotPublicPostURL(jx.Str(post, "url"), false) {
				continue
			}
			if jx.Bool(post, "attachment_recovered") || jx.Str(post, "fetched_via") == "telegram_mtproto" {
				continue
			}
			raw := jx.Copy(post)
			raw["source_key"] = source
			if sourceReviewSensitive(raw) {
				// Do not copy sensitive raw data into the shared index.
				if _, err := tx.Exec(ctx, `UPDATE public_posts SET data=data||'{"source_sensitive":true}'::jsonb,last_seen=$3
					WHERE source_key=$1 AND post_key=$2 AND last_seen<=$3`, source, key, at); err != nil {
					return err
				}
				continue
			}
			if _, err := tx.Exec(ctx, `UPDATE public_posts SET data=$3::jsonb,last_seen=$4
				WHERE source_key=$1 AND post_key=$2 AND last_seen<=$4
				AND posta_autopilot_input_revision(data)<>posta_autopilot_input_revision($3::jsonb)`,
				source, key, jx.Marshal(raw), at); err != nil {
				return err
			}
		}
		return nil
	})
}
