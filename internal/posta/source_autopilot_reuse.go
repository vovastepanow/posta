package posta

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"posta/internal/jx"
	"posta/internal/llm"
)

// A neutral registry row records identity, not a thematic or technical verdict.
// Existing registry decisions (including owner decisions) are never changed.
func rememberAutopilotIdentity(ctx context.Context, tx pgx.Tx, source string, at int64) error {
	platform, id, _, ok := autopilotSourceParts(source)
	if !ok {
		return nil
	}
	_, err := tx.Exec(ctx, `INSERT INTO source_registry(source_id,platform,url,status,first_seen_at)
		VALUES($1,$2,$3,'discovered',$4) ON CONFLICT(source_id) DO NOTHING`,
		source, platform, registryURL(platform, id), at)
	return err
}

// Update only public publisher metadata. All per-topic verdicts stay in
// source_autopilot_sources; never import a sample from the legacy registry,
// which can contain account-specific data.
func (a *App) rememberAutopilotPublicProfile(ctx context.Context, job *autopilotJob, source string, info jx.M, at time.Time) error {
	return withAutopilotLease(ctx, a.DB, job, func(tx pgx.Tx) error {
		if err := rememberAutopilotIdentity(ctx, tx, source, at.Unix()); err != nil {
			return err
		}
		title := trimRunes(strings.TrimSpace(jx.Str(info, "title")), 240)
		if title == "" {
			return nil
		}
		_, err := tx.Exec(ctx, `UPDATE source_registry SET name=$2
			WHERE source_id=$1 AND status='discovered' AND name=''`, source, title)
		return err
	})
}

const autopilotListingTTL = 20 * time.Minute
const autopilotListingMaxBytes = 512 << 10

func (a *App) autopilotReviewListing(source, feed string, reuse bool, fetch func(string) FetchResultURL) (FetchResultURL, bool) {
	if reuse && a.autopilotListings != nil {
		if hit, ok := Mem[FetchResultURL](a.autopilotListings, source); ok {
			// A copy prevents a parser from mutating a shared observation.
			hit.Bytes = append([]byte(nil), hit.Bytes...)
			return hit, true
		}
	}
	return fetch(feed), false
}

func (a *App) rememberAutopilotListing(source string, res FetchResultURL, count int) {
	if a.autopilotListings == nil || !res.OK || res.Status == 206 || count <= 0 ||
		len(res.Bytes) == 0 || len(res.Bytes) > autopilotListingMaxBytes {
		return
	}
	if _, _, _, ok := autopilotSourceParts(source); !ok {
		return
	}
	res.Bytes = append([]byte(nil), res.Bytes...)
	a.autopilotListings.Set(source, res, autopilotListingTTL)
}

// Search the shared content index for any literal profile. Search matches
// are discovery hints, not permission to deliver or approve a source.
func (a *App) autopilotNominateIndexedSources(ctx context.Context, job *autopilotJob, limit int) error {
	if !validAutopilotPublicJob(job) || job.Scope != autopilotAutoScope || limit <= 0 || a.TopicIsRestricted(job.Topic) {
		return nil
	}
	var pending int
	if err := a.DB.Pool.QueryRow(ctx, `SELECT count(*) FROM source_autopilot_sources
		WHERE scope=$1 AND topic_key=$2 AND state='candidate'`, job.Scope, job.TopicKey).Scan(&pending); err != nil {
		return err
	}
	limit = min(limit, 64-pending)
	if limit <= 0 {
		return nil
	}
	known, err := a.autopilotKnownSearchSources(ctx, job)
	if err != nil {
		return err
	}
	u := a.User(ctx, "", nil)
	by := u.searchPublicInventory(job.Topic, func(source string) bool { return !known[source] })
	if ctx.Err() != nil {
		return ctx.Err()
	}
	at := time.Now()
	for _, n := range indexedSourceNominations(by, job.Topic, known, at.Unix()) {
		platform, _, _, ok := autopilotSourceParts(n.source)
		if !ok {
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
		if err := registerAutopilotCandidateWithEvidence(ctx, a.DB, job, n.source, "discovered",
			jx.Marshal(jx.M{"discovery_origin": "indexed_post", "indexed_post_count": n.posts}), at); err != nil {
			return err
		}
		limit--
		if limit == 0 {
			break
		}
	}
	return nil
}

type indexedSourceNomination struct {
	source string
	posts int
	bestRank int
}

func indexedSourceNominations(by map[string][]jx.M, query string, known map[string]bool, at int64) []indexedSourceNomination {
	counts := map[string]indexedSourceNomination{}
	seen := map[string]bool{}
	for _, platform := range sortedKeys(by) {
		for _, post := range by[platform] {
			date := jx.Int(post, "posted_at")
			rank := inventoryRank(post, query)
			if rank == 0 || date <= 0 || date > at+300 || IsPostOutdated(date, at, 7) ||
				sourceReviewSensitive(post) || jx.Bool(post, "text_incomplete") || jx.Bool(post, "media_incomplete") ||
				jx.Bool(post, "video_unavailable") || jx.Bool(post, "advertising") || PostIsAdvertisement(post) || PostSearchIsAd(post) ||
				!autopilotPublicPostURL(jx.Str(post, "url"), false) {
				continue
			}
			author := PostSearchAuthor(post)
			if author == nil {
				continue
			}
			source, ok := autopilotCandidateID(*author)
			if !ok || known[source] || !autopilotPostMatchesSource(source, post) {
				continue
			}
			key := CandidatePostKey(post)
			if key == "" || seen[source+"\x00"+key] {
				continue
			}
			seen[source+"\x00"+key] = true
			n := counts[source]
			n.source = source
			n.posts++
			if n.bestRank == 0 || rank < n.bestRank {
				n.bestRank = rank
			}
			counts[source] = n
		}
	}
	out := make([]indexedSourceNomination, 0, len(counts))
	for _, n := range counts {
		if n.posts >= 2 {
			out = append(out, n)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].bestRank != out[j].bestRank {
			return out[i].bestRank < out[j].bestRank
		}
		if out[i].posts != out[j].posts {
			return out[i].posts > out[j].posts
		}
		return out[i].source < out[j].source
	})
	return out
}

// Repair identities that predate the unified registry in bounded batches.
// This is metadata only; no fetch, model call, verdict or owner data changes.
func (a *App) backfillAutopilotRegistry(ctx context.Context) error {
	const cursorKey = "autopilot:registry_backfill_cursor:v1"
	var cursor string
	a.KVGet(ctx, cursorKey, &cursor)
	rows, err := a.DB.Pool.Query(ctx, `SELECT s.source_id,min(s.first_seen_at)
		FROM source_autopilot_sources s
		WHERE s.scope='public' AND s.source_id>$1
		AND NOT EXISTS (SELECT 1 FROM source_registry r WHERE r.source_id=s.source_id)
		GROUP BY s.source_id ORDER BY s.source_id LIMIT 512`, cursor)
	if err != nil {
		return err
	}
	type identity struct {
		source string
		at     int64
	}
	var pending []identity
	for rows.Next() {
		var item identity
		if err := rows.Scan(&item.source, &item.at); err != nil {
			rows.Close()
			return err
		}
		pending = append(pending, item)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	if len(pending) == 0 {
		return a.KVSet(ctx, cursorKey, "", 0)
	}
	if err := a.DB.Tx(ctx, func(tx pgx.Tx) error {
		for _, item := range pending {
			if err := rememberAutopilotIdentity(ctx, tx, item.source, item.at); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return err
	}
	return a.KVSet(ctx, cursorKey, pending[len(pending)-1].source, 0)
}

// Cache only completed, sufficiently covered text reviews for initial
// public candidates. Identical sample, topic profile and resolved model
// configuration are required; explicit rechecks bypass this cache.
func sourceTextReviewKey(topic, context, hint, title string, captions []string, models []string) string {
	return "source_text_review:v1:" + repeatDigest(string(jx.Marshal([]any{
		TopicProfileVersion, topic, context, hint, title, captions, models,
	})))
}

func validCachedSourceTextReview(ev *sourceEvaluation, sampleCount int) bool {
	if ev == nil || !ev.TextOnly || ev.Text == nil || *ev.Text != ev.Score ||
		ev.Score < 0 || ev.Score > 100 || len(ev.Images) > 0 ||
		ev.ReviewedSamples < 2 || ev.ReviewedSamples > sampleCount ||
		ev.ReviewedSamples*3 < sampleCount*2 || ev.Quality == nil {
		return false
	}
	var total int64
	for _, field := range []string{"topic_relevant", "topic_adjacent", "topic_off_topic"} {
		if ev.Quality[field] == nil || jx.Int(ev.Quality, field) < 0 {
			return false
		}
		total += jx.Int(ev.Quality, field)
	}
	return total == int64(ev.ReviewedSamples) && jx.Int(ev.Quality, "topic_unknown") == int64(sampleCount)-total
}

func (a *App) autopilotReuseTextReview(ctx context.Context, job *autopilotJob, info jx.M, posts []jx.M, reuse bool,
	evaluate func(jx.M, []jx.M, string) *sourceEvaluation) *sourceEvaluation {
	if !reuse || a.LLM == nil || a.DB == nil || job.Scope != autopilotAutoScope {
		return evaluate(info, posts, job.Topic)
	}
	u := a.User(ctx, "", nil)
	format := u.TopicFormatOf(job.Topic)
	if format.Media != "optional" || format.Judge == "image" || sourcePostsHaveImages(posts) {
		return evaluate(info, posts, job.Topic)
	}
	for _, post := range posts {
		if sourceReviewSensitive(post) || PostItemHasVideo(post) || jx.Str(post, "video_via") != "" || jx.Str(post, "audio") != "" ||
			jx.Bool(post, "text_incomplete") || jx.Bool(post, "media_incomplete") || jx.Bool(post, "video_unavailable") ||
			len(jx.List(post, "source_attachments")) > 0 || len(jx.List(post, "gallery")) > 0 {
			return evaluate(info, posts, job.Topic)
		}
	}
	captions, readable := autopilotSourceCaptionSample(posts)
	if readable < 2 || readable*3 < len(captions)*2 {
		return evaluate(info, posts, job.Topic)
	}
	primary, fallback, _ := a.LLM.Resolve(ctx, llm.RoleSmart)
	if primary.Empty() {
		return evaluate(info, posts, job.Topic)
	}
	key := sourceTextReviewKey(job.Topic, u.TopicPromptContext(job.Topic), u.TopicProfileHint(job.Topic),
		trimRunes(jx.Str(info, "title"), 180), captions, []string{primary.String(), fallback.String()})
	var cached sourceEvaluation
	if a.CacheGet(ctx, key, &cached) && validCachedSourceTextReview(&cached, len(captions)) {
		return &cached
	}
	ev := evaluate(info, posts, job.Topic)
	if autopilotBudgetError(ctx) == nil && ctx.Err() == nil && validCachedSourceTextReview(ev, len(captions)) {
		a.CacheSet(ctx, key, ev, 24*time.Hour)
	}
	return ev
}
