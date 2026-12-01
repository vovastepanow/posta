package posta

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"posta/internal/config"
	"posta/internal/jx"
)

func autopilotFormatAllowsItem(u *U, topic string, post jx.M) bool {
	format := u.TopicFormatOf(topic)
	if format.Media == "required" && ContentImageKey(post) == "" {
		return false
	}
	if format.Text == "required" && runeLen(strings.TrimSpace(jx.Str(post, "text"))) < format.MinText {
		return false
	}
	return true
}

// Media is written under an immutable content-derived name while the lease and
// source decision are locked. A stale worker cannot replace another result.
func (a *App) cacheAutopilotMedia(ctx context.Context, job *autopilotJob, source, digest string, data []byte, video bool) (string, error) {
	if job.Scope != autopilotAutoScope || job.Kind != autopilotAutoKind {
		return "", nil
	}
	hash := sha256.Sum256(data)
	if len(data) == 0 || hex.EncodeToString(hash[:]) != digest {
		return "", errors.New("media digest mismatch")
	}
	var local string
	err := withAutopilotLease(ctx, a.DB, job, func(tx pgx.Tx) error {
		if err := ensureAutopilotShadowDemand(ctx, tx, job); err != nil {
			return err
		}
		if err := lockAutopilotSource(ctx, tx, job.Scope, job.TopicKey, source); err != nil {
			return err
		}
		var state string
		if err := tx.QueryRow(ctx, `SELECT state FROM source_autopilot_sources WHERE scope=$1 AND topic_key=$2 AND source_id=$3`, job.Scope, job.TopicKey, source).Scan(&state); err != nil {
			return err
		}
		if state != "probation" && state != "active" {
			return errAutopilotSourceChanged
		}
		if !video {
			local = a.MediaStoreImage("autopilot:image:"+digest, data)
			if local == "" {
				return errors.New("image cache unavailable")
			}
			return nil
		}
		ext := ""
		switch http.DetectContentType(data) {
		case "video/mp4":
			ext = "mp4"
		case "video/webm":
			ext = "webm"
		default:
			return errors.New("unsupported video format")
		}
		var err error
		local, err = a.MediaWrite(MediaCacheName("autopilot:video:"+digest, ext), data)
		return err
	})
	return local, err
}

func (a *App) saveAutopilotContentResult(ctx context.Context, job *autopilotJob, source string, post, analysis jx.M, original ...jx.M) error {
	if !validAutopilotPublicJob(job) || job.Scope != autopilotAutoScope || job.Kind != autopilotAutoKind {
		return nil
	}
	if !autopilotMediaEvidenceComplete(post, analysis) {
		return nil
	}
	posted := jx.Int(post, "posted_at")
	if !autopilotPublicPostURL(jx.Str(post, "url"), false) || posted <= 0 || posted > time.Now().Unix()+300 || IsPostOutdated(posted, 0, config.ContentMaxAgeDays) || sourceReviewSensitive(post) || !postMediaInventoryComplete(post) || jx.Bool(analysis, "tags_classification_pending") {
		return nil
	}
	if ad, ok := analysis["advertising"].(bool); !ok || ad || PostIsAdvertisement(post) {
		return nil
	}
	if a.ContentIsAdult(jx.Merge(post, jx.M{"tags": analysis["tags"]})) {
		return nil
	}
	input := post
	if len(original) > 0 {
		input = original[0]
	}
	if sourceReviewSensitive(input) || !postMediaInventoryComplete(input) {
		return nil
	}
	postJSON, analysisJSON := jx.Marshal(post), jx.Marshal(analysis)
	if len(postJSON) > 100000 || len(analysisJSON) > 50000 {
		return nil
	}
	return withAutopilotLease(ctx, a.DB, job, func(tx pgx.Tx) error {
		if err := ensureAutopilotShadowDemand(ctx, tx, job); err != nil {
			return err
		}
		if err := lockAutopilotSource(ctx, tx, job.Scope, job.TopicKey, source); err != nil {
			return err
		}
		if err := storeAssessedPublicPost(ctx, tx, source, input); err != nil {
			return err
		}
		revision, err := autopilotInputRevision(ctx, tx, input)
		if err != nil {
			return err
		}
		current, err := autopilotPublicRevisionCurrent(ctx, tx, source, CandidatePostKey(input), revision, false)
		if err != nil || !current {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO source_autopilot_content_results(scope,topic_key,source_id,post_hash,post,analysis,published_at,assessed_at,policy_version,input_revision)
			SELECT $1,$2,$3,$4,$5,$6,$7,$8,$9,$10 WHERE EXISTS(SELECT 1 FROM source_autopilot_sources WHERE scope=$1 AND topic_key=$2 AND source_id=$3 AND state IN ('probation','active'))
			ON CONFLICT(scope,topic_key,source_id,post_hash) DO UPDATE SET post=EXCLUDED.post,analysis=EXCLUDED.analysis,assessed_at=EXCLUDED.assessed_at,policy_version=EXCLUDED.policy_version,input_revision=EXCLUDED.input_revision`,
			job.Scope, job.TopicKey, source, repeatDigest(CandidatePostKey(post)), postJSON, analysisJSON, jx.Int(post, "posted_at"), time.Now().Unix(), TopicProfileVersion, revision)
		return err
	})
}

func (a *App) deliverAutopilotTopicContent(ctx context.Context, job *autopilotJob) error {
	return a.deliverAutopilotTopicContentMode(ctx, job, false)
}

// Direct public posts need no source promotion. Deliver them immediately
// after independent assessment, before slow feed verification runs.
func (a *App) deliverAutopilotDirectTopicContent(ctx context.Context, job *autopilotJob) error {
	return a.deliverAutopilotTopicContentMode(ctx, job, true)
}

func (a *App) deliverAutopilotTopicContentMode(ctx context.Context, job *autopilotJob, directOnly bool) (resultErr error) {
	if job.Scope != autopilotAutoScope || job.Kind != autopilotAutoKind {
		return nil
	}
	// Ignore historical generations and expired results before walking sources.
	// This is only a scheduling optimisation; individual delivery still
	// revalidates each result and each owner's admission in the transaction.
	now := time.Now()
	args := []any{job.Scope, job.TopicKey, now.Add(-autopilotDirectMaxAge).Unix(), TopicProfileVersion}
	query := `SELECT source_id,true AS direct FROM source_autopilot_direct_results r
		WHERE scope=$1 AND topic_key=$2 AND published_at >= $3 AND assessed_at >= $3 AND policy_version=$4 AND ` + autopilotCurrentDirectRevisionSQL + `
		GROUP BY source_id ORDER BY max(published_at) DESC,source_id`
	if !directOnly {
		args = append(args, now.Add(-time.Duration(config.ContentMaxAgeDays)*24*time.Hour).Unix())
		query = `SELECT source_id,direct FROM (
			SELECT r.source_id,false AS direct,CASE WHEN s.state='active' THEN 1 ELSE 2 END AS priority,max(r.published_at) AS newest
			FROM source_autopilot_content_results r
			JOIN source_autopilot_sources s ON s.scope=r.scope AND s.topic_key=r.topic_key AND s.source_id=r.source_id
			WHERE r.scope=$1 AND r.topic_key=$2 AND ` + deliverableFeedSourceSQL + `
			AND r.published_at >= $5 AND r.policy_version=$4
			AND r.assessed_at >= COALESCE((s.evidence->>'full_recheck_at')::bigint,0)
			AND ` + autopilotCurrentContentRevisionSQL + `
			GROUP BY r.source_id,s.state
			UNION ALL
			SELECT source_id,true AS direct,0 AS priority,max(published_at) AS newest FROM source_autopilot_direct_results r
			WHERE scope=$1 AND topic_key=$2 AND published_at >= $3 AND assessed_at >= $3 AND policy_version=$4 AND ` + autopilotCurrentDirectRevisionSQL + `
			GROUP BY source_id
		) ready ORDER BY priority,newest DESC,source_id`
	}
	rows, err := a.DB.Pool.Query(ctx, query, args...)
	if err != nil {
		return err
	}
	var sources []autopilotDeliverySource
	for rows.Next() {
		var source autopilotDeliverySource
		if err := rows.Scan(&source.id, &source.direct); err != nil {
			rows.Close()
			return err
		}
		sources = append(sources, source)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	audit := &autopilotDeliveryAudit{owners: map[string]map[string]int{}}
	ctx = context.WithValue(ctx, autopilotDeliveryAuditKey{}, audit)
	defer func() {
		if ctx.Err() == nil && preparedReceiver(ctx) == "" {
			a.saveAutopilotDeliveryAudit(ctx, job, directOnly, audit, resultErr == nil)
		}
	}()
	return autopilotDeliverEachSource(ctx, sources, func(source autopilotDeliverySource) error {
		return a.deliverAutopilotSourceContent(ctx, job, source.id, source.direct)
	})
}

type autopilotDeliverySource struct {
	id     string
	direct bool
}

// A transient failure while delivering one source should not block other
// independent sources. Report the first failure so the job can retry later.
// Cancellation and revoked leases are not recoverable within this iteration.
func autopilotDeliverEachSource(ctx context.Context, sources []autopilotDeliverySource, deliver func(autopilotDeliverySource) error) error {
	var firstErr error
	for _, source := range sources {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := deliver(source); err != nil {
			if errors.Is(err, errAutopilotLeaseLost) || errors.Is(err, errAutopilotBudgetExhausted) {
				return err
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	return firstErr
}

// Deliver public, already assessed content separately for each subscriber. The
// final pool transaction rechecks that owner's demand, override, source state
// and lease; no user history or private content enters the public evidence.
func (a *App) deliverAutopilotContent(ctx context.Context, job *autopilotJob, source string) error {
	return a.deliverAutopilotSourceContent(ctx, job, source, false)
}

func (a *App) deliverAutopilotSourceContent(ctx context.Context, job *autopilotJob, source string, direct bool) error {
	if job.Scope != autopilotAutoScope || job.Kind != autopilotAutoKind {
		return nil
	}
	table := "source_autopilot_content_results"
	age := time.Duration(config.ContentMaxAgeDays) * 24 * time.Hour
	if direct {
		table, age = "source_autopilot_direct_results", autopilotDirectMaxAge
	}
	// Direct results are independent of the source trial. Old source-feed
	// assessments remain stored, but cannot deliver again until rechecked.
	recheckFilter := " AND " + autopilotCurrentDirectRevisionSQL
	if !direct {
		recheckFilter = " AND assessed_at >= " + autopilotFullRecheckEpochSQL + " AND " + autopilotCurrentContentRevisionSQL
	}
	// Both table names are constants owned by this function.
	rows, err := a.DB.Pool.Query(ctx, `SELECT post,analysis,assessed_at FROM `+table+` r
		WHERE scope=$1 AND topic_key=$2 AND source_id=$3 AND published_at >= $4
		AND policy_version=$5`+recheckFilter+` ORDER BY published_at DESC LIMIT 100`,
		job.Scope, job.TopicKey, source, time.Now().Add(-age).Unix(), TopicProfileVersion)
	if err != nil {
		return err
	}
	type assessed struct {
		post, analysis jx.M
		at             int64
	}
	var items []assessed
	for rows.Next() {
		var post, analysis []byte
		var at int64
		if err := rows.Scan(&post, &analysis, &at); err != nil {
			rows.Close()
			return err
		}
		items = append(items, assessed{jx.Unmarshal(post), jx.Unmarshal(analysis), at})
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	if len(items) == 0 {
		return nil
	}
	rows, err = a.DB.Pool.Query(ctx, `SELECT user_id,topic,posts_per_day,horizon_days FROM source_autopilot_demands WHERE topic_key=$1 AND mode='auto' AND NOT paused AND posts_per_day>0 AND ($2='' OR user_id=$2) ORDER BY user_id`, job.TopicKey, preparedReceiver(ctx))
	if err != nil {
		return err
	}
	type subscriber struct {
		owner, topic  string
		rate, horizon float64
	}
	var subscribers []subscriber
	for rows.Next() {
		var s subscriber
		if err := rows.Scan(&s.owner, &s.topic, &s.rate, &s.horizon); err != nil {
			rows.Close()
			return err
		}
		subscribers = append(subscribers, s)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	var firstUserErr error
	for _, s := range subscribers {
		if err := ctx.Err(); err != nil {
			return err
		}
		subscriberCtx := ctx
		if preparedReceiver(ctx) == "" {
			subscriberCtx = contextWithAutopilotLease(ctx, job)
		}
		u := a.User(subscriberCtx, s.owner, nil)
		count := func(reason string, n int) { autopilotDeliveryAuditCount(ctx, s.owner, reason, n) }
		count("sources_considered", 1)
		count("saved_rows_considered", len(items))
		if sourceExcludedByOverride(u.sourceOverridesForTopic(s.topic), source) {
			count("source_excluded", len(items))
			continue
		}
		allowedBlog, blogErr := u.personalBlogSourceAllowed(s.topic, source)
		if blogErr != nil {
			count("personal_blog_check_error", len(items))
			if firstUserErr == nil {
				firstUserErr = blogErr
			}
			continue
		}
		if !allowedBlog {
			count("personal_blog_filter", len(items))
			continue
		}
		available, err := u.AutopilotAvailableSupply(s.topic)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if firstUserErr == nil {
				firstUserErr = err
			}
			continue
		}
		demand := calculateAutopilotDemand(s.rate, s.horizon, available)
		remaining := max(0, min(demand.Deficit, u.TInt("pool_target")-available))
		if remaining == 0 {
			count("demand_already_satisfied", len(items))
			continue
		}
		filters := u.ContentFilterValues()
		frozen := map[string]bool{}
		if jx.Bool(filters, "active_sources_only") {
			frozen = u.FrozenSourceLabels()
		}
		for _, item := range items {
			if remaining == 0 {
				break
			}
			post, analysis := item.post, item.analysis
			if post == nil || analysis == nil || jx.Bool(analysis, "tags_classification_pending") {
				count("incomplete_saved_result", 1)
				continue
			}
			if direct && (item.at < time.Now().Add(-autopilotDirectMaxAge).Unix() ||
				!autopilotDirectPostEligible(u, source, s.topic, post, analysis, time.Now().Unix())) {
				count("direct_revalidation_failed", 1)
				continue
			}
			isVideo := PostItemHasVideo(post)
			isImage := ContentImageKey(post) != ""
			if !autopilotMediaEvidenceComplete(post, analysis) {
				count("incomplete_saved_result", 1)
				continue
			}
			if PostItemHasMedia(post) {
				// Every album attachment must still have its assessed local bytes.
				if item.at <= 0 || !autopilotSavedMediaReady(post, analysis, a.MediaExisting) {
					count("media_missing", 1)
					continue
				}
			} else if !u.TBool("text_posts") || !u.TopicsAcceptText([]string{s.topic}) {
				count("text_disabled", 1)
				continue
			}
			if jx.Int(post, "posted_at") <= 0 || IsPostOutdated(jx.Int(post, "posted_at"), 0, config.ContentMaxAgeDays) {
				count("post_outdated", 1)
				continue
			}
			if !autopilotFormatAllowsItem(u, s.topic, post) {
				count("topic_format_filter", 1)
				continue
			}
			// Preserve the independently verified author evidence for the
			// final leased transaction. The display record may normalize its
			// source URL, but cannot change what was assessed.
			verifiedPost := post
			post = jx.Copy(post)
			post["source_key"], post["source_url"] = source, jx.Str(post, "url")
			if jx.Str(post, "source") == "" {
				platform, id, _, _ := autopilotSourceParts(source)
				if platform == PlatformRSS {
					id = hostOf(id)
				}
				post["source"] = SourceDisplayName(platform, id)
			}
			text := AnalysisText(post)
			if (!isImage && !isVideo && text == "") || !u.preparedShelfMatches(s.topic, post, analysis) || u.contentAdmissionReason(analysis, post, s.topic, text) != "" {
				count("content_admission_failed", 1)
				continue
			}
			format := ""
			if !isImage && !isVideo {
				format = "text"
			}
			rec := analysisRecord(analysis, post, s.topic, format)
			if IsPreparedTopic(s.topic) {
				rec["prepared_public_result"] = true
			}
			if !isImage && !isVideo {
				rec["image_local"] = ""
				rec["phash"], rec["image"], rec["images"], rec["captions"] = "", "", []any{}, []any{text}
			} else if album, _ := completePostAlbum(post); len(album) > 1 {
				rec = autopilotLocalAlbumRecord(rec, album)
			} else {
				rec = autopilotLocalSingleRecord(rec, isVideo)
			}
			if !u.PoolItemInTopic(rec, s.topic, s.topic, u.AdultAllowed()) {
				count("personal_topic_or_safety_filter", 1)
				continue
			}
			if !poolMatchesDisplayFilters(rec, filters, frozen) {
				count("display_filter", 1)
				continue
			}
			count("pool_attempted", 1)
			deliveryCtx := withAutopilotDelivery(u.Ctx, s.owner, source, s.topic, verifiedPost, analysis)
			if direct {
				deliveryCtx = withAutopilotDirectDelivery(u.Ctx, s.owner, source, s.topic, verifiedPost, analysis)
			}
			delivery := a.User(deliveryCtx, s.owner, nil)
			if delivery.AddItemToPoolSafely(rec) {
				remaining--
				count("pool_added", 1)
			} else {
				count("pool_not_added", 1)
			}
		}
	}
	return firstUserErr
}
