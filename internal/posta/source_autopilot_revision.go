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
	AND encode(sha256(convert_to(p.post_key,'UTF8')),'hex')=r.post_hash
	AND NOT (posta_autopilot_input_revision(p.data)=r.input_revision AND ` + publicEmbeddingSafeSQL + `))`

const autopilotCurrentEvidenceRevisionSQL = `NOT EXISTS (
	SELECT 1 FROM public_posts p WHERE p.source_key=e.source_id
	AND encode(sha256(convert_to(p.post_key,'UTF8')),'hex')=e.post_hash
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

const autopilotCurrentDirectRevisionSQL = `EXISTS (
	SELECT 1 FROM public_posts p WHERE p.source_key=r.source_id
	AND encode(sha256(convert_to(p.post_key,'UTF8')),'hex')=r.post_hash
	AND posta_autopilot_input_revision(p.data)=posta_autopilot_input_revision(r.post)
	AND ` + publicEmbeddingSafeSQL + `)`

func autopilotDeliveryRevisionCurrent(ctx context.Context, tx pgx.Tx, job *autopilotJob, guard autopilotDeliveryGuard) error {
	key := CandidatePostKey(guard.post)
	if key == "" || !autopilotMediaEvidenceComplete(guard.post, guard.analysis) {
		return errAutopilotSourceChanged
	}
	var revision string
	var err error
	if guard.direct {
		revision, err = autopilotInputRevision(ctx, tx, guard.post)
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
	current, err := autopilotPublicRevisionCurrent(ctx, tx, guard.source, key, revision, guard.direct)
	if err != nil {
		return err
	}
	if !current {
		return errAutopilotSourceChanged
	}
	return nil
}
