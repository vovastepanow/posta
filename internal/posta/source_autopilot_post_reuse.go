package posta

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"posta/internal/jx"
)

// A post found in search is not a representative sample of its publisher.
// Reuse its editorial verdict only when the ordinary feed review independently
// encounters that exact post. Never copy a different topic, revision or
// assessment generation, and never count another collection pass here.
func (a *App) reuseDirectFeedAssessment(ctx context.Context, job *autopilotJob, source string, input jx.M) (bool, error) {
	if !validAutopilotPublicJob(job) || job.Scope != autopilotAutoScope || job.Kind != autopilotAutoKind ||
		!autopilotPostMatchesSource(source, input) || sourceReviewSensitive(input) ||
		!postMediaInventoryComplete(input) || a.LLM == nil {
		return false, nil
	}
	u := a.User(ctx, "", nil)
	if u.analysisPrivate(job.Topic, input) || a.publicContentExcluded(input) {
		return false, nil
	}
	key := CandidatePostKey(input)
	if key == "" {
		return false, nil
	}
	hash := repeatDigest(key)
	at := time.Now()
	// Most feed posts have never been seen by direct discovery. Avoid a
	// leased write transaction for those posts; repeat every condition
	// under the lease before actually transferring proof.
	var exists bool
	if err := a.DB.Pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM source_autopilot_direct_results
		WHERE scope=$1 AND topic_key=$2 AND source_id=$3 AND post_hash=$4
		AND policy_version=$5 AND assessed_at >= $6)`,job.Scope,job.TopicKey,source,hash,
		TopicProfileVersion,at.Add(-autopilotDirectMaxAge).Unix()).Scan(&exists); err != nil || !exists {
		return false,err
	}
	reused := false
	err := withAutopilotLease(ctx, a.DB, job, func(tx pgx.Tx) error {
		if err := ensureAutopilotShadowDemand(ctx, tx, job); err != nil {
			return err
		}
		if err := lockAutopilotSource(ctx, tx, job.Scope, job.TopicKey, source); err != nil {
			return err
		}
		revision, err := autopilotInputRevision(ctx, tx, input)
		if err != nil {
			return err
		}
		// Respect both the source lifecycle and an explicit full recheck.
		// Do not replace an existing feed verdict with a search-selected one.
		var raw, proof []byte
		var assessed int64
		err = tx.QueryRow(ctx, `SELECT r.post,r.analysis,r.assessed_at
			FROM source_autopilot_direct_results r
			JOIN source_autopilot_sources s USING(scope,topic_key,source_id)
			WHERE r.scope=$1 AND r.topic_key=$2 AND r.source_id=$3 AND r.post_hash=$4
			AND r.policy_version=$5 AND r.published_at >= $6 AND r.assessed_at >= $6
			AND r.assessed_at >= `+autopilotFullRecheckEpochSQL+`
			AND s.state IN ('probation','active')
			AND `+autopilotDirectRevisionSQL+`=$7
			AND NOT EXISTS (SELECT 1 FROM source_autopilot_overrides o
				WHERE o.scope=$1 AND o.topic_key=$2 AND o.source_id=$3 AND o.owner_id='' AND o.decision='excluded')
			AND NOT EXISTS (SELECT 1 FROM source_autopilot_post_evidence e
				WHERE e.scope=$1 AND e.topic_key=$2 AND e.source_id=$3 AND e.post_hash=$4
				AND e.policy_version=$5 AND e.input_revision=$7 AND NOT e.eligible
				AND e.observed_at >= `+autopilotFullRecheckEpochSQL+`)
			FOR SHARE OF r,s`, job.Scope, job.TopicKey, source, hash, TopicProfileVersion,
			at.Add(-autopilotDirectMaxAge).Unix(), revision).Scan(&raw,&proof,&assessed)
		if errors.Is(err, pgx.ErrNoRows) { return nil }
		if err != nil { return err }
		post, analysis := jx.Unmarshal(raw), jx.Unmarshal(proof)
		if !autopilotDirectPostEligible(u,source,job.Topic,post,analysis,at.Unix()) ||
			!autopilotSavedMediaReady(post,analysis,a.MediaExisting) ||
			CandidatePostKey(post)!=key {
			return nil
		}
		current, err := autopilotPublicRevisionCurrent(ctx,tx,source,key,revision,true)
		if err != nil || !current { return err }
		fingerprint := ""
		if album, _ := completePostAlbum(post); len(album)>1 {
			fingerprint = "album:"+repeatDigest(strings.Join(jx.Strs(post,"repeat_file_hashes"),":"))
		} else if PostItemHasVideo(post) {
			fingerprint = "video:"+jx.Strs(post,"repeat_file_hashes")[0]
		} else if PostItemHasMedia(post) {
			fingerprint = "image:"+jx.Strs(post,"repeat_file_hashes")[0]
		} else {
			fingerprint = CandidateTextKey(jx.Merge(post,jx.M{"text_post":true}))
			if fingerprint!="" { fingerprint=repeatDigest(fingerprint) }
		}
		if strings.TrimSpace(fingerprint)=="" { return nil }
		// Preserve the original time of assessment; a copy must not extend
		// the validity of the model's decision or bypass a requested recheck.
		_, err = tx.Exec(ctx,`INSERT INTO source_autopilot_content_results
			(scope,topic_key,source_id,post_hash,post,analysis,published_at,assessed_at,policy_version,input_revision)
			VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)
			ON CONFLICT(scope,topic_key,source_id,post_hash) DO UPDATE SET
				post=EXCLUDED.post,analysis=EXCLUDED.analysis,published_at=EXCLUDED.published_at,
				assessed_at=EXCLUDED.assessed_at,policy_version=EXCLUDED.policy_version,input_revision=EXCLUDED.input_revision
			WHERE source_autopilot_content_results.assessed_at <= EXCLUDED.assessed_at
				OR source_autopilot_content_results.policy_version<>EXCLUDED.policy_version`,
			job.Scope,job.TopicKey,source,hash,jx.Marshal(post),jx.Marshal(analysis),jx.Int(post,"posted_at"),assessed,TopicProfileVersion,revision)
		if err != nil { return err }
		if err=writeAutopilotPostEvidenceTx(ctx,tx,job,source,autopilotPostEvidence{
			PostHash:hash,ContentHash:fingerprint,PublishedAt:jx.Int(post,"posted_at"),
			ObservedAt:assessed,Relevant:true,Eligible:true,
		},revision);err!=nil { return err }
		reused=true
		return nil
	})
	return reused && err==nil,err
}


// An independently discovered candidate from an already productive source
// needs no second model call if the exact feed verdict is still deliverable.
// Unlike the direct-to-feed transfer, this is only a read optimisation:
// it neither creates a direct result nor nominates the source.
func (a *App) autopilotFeedResultReady(ctx context.Context, job *autopilotJob, source string, input jx.M, revision string) (bool,error) {
	if !validAutopilotPublicJob(job) || job.Scope!=autopilotAutoScope || job.Kind!=autopilotAutoKind || a.LLM==nil {
		return false,nil
	}
	u:=a.User(ctx,"",nil)
	if !autopilotPostMatchesSource(source,input) || !postMediaInventoryComplete(input) ||
		u.analysisPrivate(job.Topic,input) || a.publicContentExcluded(input) || sourceReviewSensitive(input) {
		return false,nil
	}
	var raw, proof []byte
	err:=a.DB.Pool.QueryRow(ctx,`SELECT r.post,r.analysis
		FROM source_autopilot_content_results r
		JOIN source_autopilot_sources s USING(scope,topic_key,source_id)
		WHERE r.scope=$1 AND r.topic_key=$2 AND r.source_id=$3 AND r.post_hash=$4 AND r.policy_version=$5
		AND r.input_revision=$6 AND r.assessed_at >= `+autopilotFullRecheckEpochSQL+`
		AND r.published_at >= $7 AND s.state IN ('probation','active')
		AND `+autopilotCurrentContentRevisionSQL+`
		AND NOT EXISTS (SELECT 1 FROM source_autopilot_overrides o
			WHERE o.scope=$1 AND o.topic_key=$2 AND o.source_id=$3 AND o.owner_id='' AND o.decision='excluded')`,
		job.Scope,job.TopicKey,source,repeatDigest(CandidatePostKey(input)),TopicProfileVersion,revision,
		time.Now().Add(-autopilotDirectMaxAge).Unix()).Scan(&raw,&proof)
	if errors.Is(err,pgx.ErrNoRows) { return false,nil }
	if err!=nil { return false,err }
	post,analysis:=jx.Unmarshal(raw),jx.Unmarshal(proof)
	if post==nil || analysis==nil || CandidatePostKey(post)!=CandidatePostKey(input) ||
		PostItemHasMedia(post)!=PostItemHasMedia(input) ||
		jx.Bool(analysis,"tags_classification_pending") || jx.Str(analysis,"model")=="" ||
		a.publicContentExcluded(post) || len(contentSafetyLabels(analysis["tags"]))>0 {
		return false,nil
	}
	return autopilotSavedMediaReady(post,analysis,a.MediaExisting) &&
		u.contentAdmissionReason(analysis,post,job.Topic,AnalysisText(post))=="",nil
}
