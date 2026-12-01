package posta

import (
	"context"
	"errors"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
	"posta/internal/config"
	"posta/internal/jx"
)

func (a *App) storePublisherObservation(ctx context.Context, item publisherCorpusItem, status int) error {
	source, ok := autopilotCandidateID(item.Candidate)
	if !ok {
		return nil
	}
	keys := []string{}
	var posts []jx.M
	for _, p := range item.Posts[:min(20, len(item.Posts))] {
		if sourceReviewSensitive(p) {
			continue
		}
		key := CandidatePostKey(p)
		if key == "" {
			continue
		}
		keys = append(keys, key)
		posts = append(posts, p)
	}
	// Metadata ingestion explicitly avoids starting neutral vision/analysis
	// workers for the unranked candidate pool.
	a.storePublicPostObservations(ctx, item.Candidate.Platform, source, posts, false)
	return autopilotEffectTx(ctx, a.DB, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO publisher_retrieval_sources(source_key,title,post_keys,observed_at,http_status)
   VALUES($1,$2,$3,$4,$5) ON CONFLICT(source_key) DO UPDATE SET title=EXCLUDED.title,
   post_keys=EXCLUDED.post_keys,observed_at=EXCLUDED.observed_at,http_status=EXCLUDED.http_status`, source, trimRunes(jx.Str(item.Candidate.Info, "title"), 120), keys, now(), status)
		return err
	})
}

func (a *App) loadPublisherCorpus(ctx context.Context) ([]publisherCorpusItem, error) {
	// Bound source count and fields transferred. No private pools or history
	// take part in the shared publisher index.
	rows, err := a.DB.Pool.Query(ctx, `SELECT s.source_key,s.title,p.post_key,
  p.data-'previous_complete_snapshot',left(coalesce(m.description,''),1000)
 FROM (SELECT * FROM publisher_retrieval_sources WHERE observed_at>=$1
  ORDER BY observed_at DESC,source_key LIMIT 256) s
 JOIN public_posts p ON p.source_key=s.source_key AND p.post_key=ANY(s.post_keys)
 LEFT JOIN public_post_media_observations m ON m.source_key=p.source_key AND m.post_key=p.post_key
 WHERE `+publicEmbeddingSafeSQL+` ORDER BY s.source_key,p.last_seen DESC`, time.Now().Add(-publisherSnapshotTTL).Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []publisherCorpusItem
	bySource := map[string]int{}
	for rows.Next() {
		var source, title, key, observation string
		var raw []byte
		if err := rows.Scan(&source, &title, &key, &raw, &observation); err != nil {
			return nil, err
		}
		index, exists := bySource[source]
		if !exists {
			platform, id, _, ok := autopilotSourceParts(source)
			if !ok {
				continue
			}
			index = len(items)
			bySource[source] = index
			items = append(items, publisherCorpusItem{Candidate: DiscoveryCandidate{Platform: platform, ID: id, OriginKind: "post_corpus", Info: jx.M{"title": title}}})
		}
		post := jx.Unmarshal(raw)
		post["source_key"] = source
		if observation != "" {
			post["retrieval_description"] = observation
		}
		items[index].Posts = append(items[index].Posts, post)
	}
	return items, rows.Err()
}

func (a *App) backfillPublisherCorpus(ctx context.Context) {
	if a.publisherEncoder == nil || !a.TBool("publisher_content_search") {
		return
	}
	items, err := a.loadPublisherCorpus(ctx)
	if err != nil {
		return
	}
	var documents []string
	for _, item := range items {
		docs, _, _ := publisherRetrievalDocuments(item.Posts, now())
		documents = append(documents, docs...)
	}
	if len(documents) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	_, _, _, _ = a.publisherRetrievalVectors(ctx, "", documents)
}

func (u *U) inspectPublisherCandidate(candidate DiscoveryCandidate) (publisherCorpusItem, error) {
	item := publisherCorpusItem{Candidate: candidate}
	source, ok := autopilotCandidateID(candidate)
	if !ok {
		return item, nil
	}
	platform, id, _, _ := autopilotSourceParts(source)
	feed := id
	if platform != PlatformRSS {
		feed = source
	}
	result := u.readPublisherListing(feed)
	if !result.OK {
		return item, nil
	}
	posts, reason := autopilotParseReviewListing(platform, id, feed, result)
	if reason != "" {
		return item, nil
	}
	for _, p := range posts {
		normalizeSharedPublicPost(platform, id, p)
	}
	item.Posts = posts
	if err := u.storePublisherObservation(u.Ctx, item, result.Status); err != nil {
		return item, err
	}
	return item, nil
}

func publisherCandidateResults(items []publisherCorpusItem, known map[string]bool, limit int) []DiscoveryCandidate {
	if limit <= 0 {
		return nil
	}
	var out []DiscoveryCandidate
	at := now()
	for _, item := range items {
		direct := jx.ToStrs(item.Candidate.Info["publisher_direct_matching_urls"])
		if item.Status != "ranked" || len(item.Documents) < 3 || item.Score < publisherRetrievalMinimumScore || len(direct) < 2 {
			continue
		}
		freshMatch := false
		for _, p := range item.Posts {
			date := jx.Int(p, "posted_at")
			if date >= at-config.ContentMaxAgeDays*86400 && date <= at+300 && contains(direct, jx.Str(p, "url")) {
				freshMatch = true
				break
			}
		}
		if !freshMatch {
			continue
		}
		source, ok := autopilotCandidateID(item.Candidate)
		if !ok || known[source] {
			continue
		}
		candidate := item.Candidate
		candidate.OriginKind = "post_corpus"
		candidate.Info = jx.Merge(candidate.Info, jx.M{"publisher_retrieval_v": publisherRetrievalVersion,
			"publisher_score": item.Score, "publisher_post_similarity": item.Scores, "publisher_evidence_urls": item.URLs, "publisher_recent_posts": max(len(item.URLs), item.Sampled)})
		out = append(out, candidate)
		if len(out) >= limit {
			break
		}
	}
	return out
}

type publisherSearchResult struct {
	Sources []DiscoveryCandidate
	Posts   map[string][]jx.M
}

func publisherSearchSelection(items []publisherCorpusItem, known map[string]bool) publisherSearchResult {
	selected := map[string]bool{}
	result := publisherSearchResult{Sources: publisherCandidateResults(items, known, 4), Posts: map[string][]jx.M{}}
	for _, item := range items {
		if item.Status != "ranked" && item.Status != "incidental_match" {
			continue
		}
		urls := map[string]bool{}
		for _, url := range jx.ToStrs(item.Candidate.Info["publisher_direct_matching_urls"]) {
			urls[url] = true
		}
		ordered := append([]jx.M(nil), item.Posts...)
		sort.SliceStable(ordered, func(i, j int) bool { return jx.Int(ordered[i], "posted_at") > jx.Int(ordered[j], "posted_at") })
		for _, p := range ordered {
			url := jx.Str(p, "url")
			if urls[url] && !selected[url] && !sourceReviewSensitive(p) {
				selected[url] = true
				copy := jx.Copy(p)
				delete(copy, "retrieval_description")
				result.Posts[item.Candidate.Platform] = append(result.Posts[item.Candidate.Platform], copy)
			}
		}
	}
	return result
}

// Keep each original publication separate from its author's recent listing.
// Three search hits are a query-biased sample and cannot establish recurrence.
func publisherSearchHits(posts map[string][]jx.M, alreadyRead map[string]bool, at int64) []publisherCorpusItem {
	var hits []publisherCorpusItem
	seen := map[string]bool{}
	groups := make([][]jx.M, 0, len(posts))
	for _, platform := range sortedKeys(posts) {
		groups = append(groups, posts[platform])
	}
	visitInterleaved(groups, func(post jx.M) bool {
		url := jx.Str(post, "url")
		if alreadyRead[url] || seen[url] || sourceReviewSensitive(post) {
			return true
		}
		author := PostSearchAuthor(post)
		if author == nil {
			return true
		}
		id, ok := autopilotCandidateID(*author)
		if !ok {
			return true
		}
		if len(autopilotSafePostHints(id, []jx.M{post}, at)) == 0 && !autopilotDirectImageInput(id, post, at) && !autopilotDirectComplexInput(id, post, at) {
			return true
		}
		docs, urls, sampled := publisherRetrievalDocuments([]jx.M{post}, at)
		if len(docs) == 0 {
			return true
		}
		seen[url] = true
		hits = append(hits, publisherCorpusItem{Candidate: *author, Posts: []jx.M{post}, Documents: docs, URLs: urls, Sampled: sampled})
		return len(hits) < autopilotDirectMaxPerRun
	})
	return hits
}

// When the author judge is out of calls, send locally ranked public posts
// to the ordinary full post analysis. No new author verdict is inferred.
func addPublisherPostCandidates(result publisherSearchResult, ranked []publisherCorpusItem) publisherSearchResult {
	if result.Posts == nil {
		result.Posts = map[string][]jx.M{}
	}
	seen := map[string]bool{}
	for _, items := range result.Posts {
		for _, p := range items {
			seen[CandidatePostKey(p)] = true
		}
	}
	for _, it := range ranked[:min(8, len(ranked))] {
		for _, post := range it.Posts {
			key := CandidatePostKey(post)
			if key == "" || seen[key] || sourceReviewSensitive(post) || PostIsAdvertisement(post) {
				continue
			}
			seen[key] = true
			copy := jx.Copy(post)
			delete(copy, "retrieval_description")
			platform := it.Candidate.Platform
			result.Posts[platform] = append(result.Posts[platform], copy)
		}
	}
	return result
}

// First search the shared recent-post corpus. External services expand that
// corpus when coverage is insufficient; they no longer determine admission
// order from catalog categories, source titles or one-off video matches.
func (a *App) retrievePublishers(ctx context.Context, u *U, topic, query string, backends []func() []DiscoveryCandidate, known map[string]bool, statuses map[string]string) (publisherSearchResult, error) {
	items, err := a.loadPublisherCorpus(ctx)
	if err != nil {
		return publisherSearchResult{}, err
	}
	indexed := map[string]bool{}
	bySource := map[string]int{}
	for i, item := range items {
		source, _ := autopilotCandidateID(item.Candidate)
		indexed[source] = true
		bySource[source] = i
	}
	var checked []publisherCorpusItem
	judged := map[string]bool{}
	if len(items) > 0 {
		ranked, _, err := a.rankPublisherCorpus(ctx, topic, query, items)
		if err != nil {
			return publisherSearchResult{}, err
		}
		checked, err = a.rerankPublisherCorpus(ctx, topic, query, ranked[:min(len(ranked), 8)])
		first := publisherSearchSelection(checked, known)
		if errors.Is(err, errPublisherIntentAllowance) {
			return addPublisherPostCandidates(first, ranked), nil
		}
		if err != nil || len(first.Sources) >= 4 {
			return first, err
		}
		for _, item := range checked {
			source, _ := autopilotCandidateID(item.Candidate)
			judged[source] = true
		}
	}
	// A bounded expansion reads actual native listings. No editorial analysis
	// runs here and a directory's popularity cannot increase the final score.
	// Search publications before using publisher catalogs. The author of a
	// hit is only a corpus-expansion seed; its recent feed must earn its rank.
	var nativePosts map[string][]jx.M
	minimumBackends := 2
	if job, ok := ctx.Value(autopilotLeaseContextKey{}).(*autopilotJob); ok && job != nil {
		publicationRoute := func() []DiscoveryCandidate {
			postCtx := withAutopilotSearchFetchCap(ctx, 20)
			posts, err := a.autopilotSearchPublicationPosts(postCtx, job, preparedPublisherQuery(topic, query, "posts"), statuses)
			if err != nil {
				return nil
			}
			nativePosts = posts
			return autopilotCandidatesFromPosts(posts, now(), 12)
		}
		backends = append([]func() []DiscoveryCandidate{publicationRoute}, backends...)
		minimumBackends++
	}
	raw := autopilotRunSearchBackendsAdaptiveKnown(ctx, 0, backends, minimumBackends, 12, known)
	for _, candidate := range raw[:min(12, len(raw))] {
		source, ok := autopilotCandidateID(candidate)
		if !ok {
			continue
		}
		if indexed[source] {
			i := bySource[source]
			items[i].Candidate.Info = jx.Merge(items[i].Candidate.Info, jx.M{"retrieval_seed": true})
			continue
		}
		if ctx.Err() != nil {
			return publisherSearchSelection(checked, known), ctx.Err()
		}
		item, err := u.inspectPublisherCandidate(candidate)
		if err != nil {
			return publisherSearchSelection(checked, known), err
		}
		indexed[source] = true
		bySource[source] = len(items)
		item.Candidate.Info = jx.Merge(item.Candidate.Info, jx.M{"retrieval_seed": true})
		items = append(items, item)
	}
	// Only newly discovered or previously unexamined native hits need a
	// second judgement. Keep all completed matches, including single posts.
	var expansion []publisherCorpusItem
	for _, item := range items {
		source, _ := autopilotCandidateID(item.Candidate)
		if !judged[source] && jx.Bool(item.Candidate.Info, "retrieval_seed") {
			expansion = append(expansion, item)
		}
	}
	ranked := []publisherCorpusItem{}
	if len(expansion) > 0 {
		var rankErr error
		ranked, _, rankErr = a.rankPublisherCorpus(ctx, topic, query, expansion)
		if rankErr != nil {
			return publisherSearchSelection(checked, known), rankErr
		}
	}
	read := map[string]bool{}
	for _, group := range [][]publisherCorpusItem{checked, ranked} {
		for _, item := range group {
			for _, url := range item.URLs {
				read[url] = true
			}
		}
	}
	ranked = append(ranked, publisherSearchHits(nativePosts, read, now())...)
	if len(ranked) > 0 {
		judgments, judgeErr := a.rerankPublisherCorpus(ctx, topic, query, ranked)
		checked = append(checked, judgments...)
		if errors.Is(judgeErr, errPublisherIntentAllowance) {
			return addPublisherPostCandidates(publisherSearchSelection(checked, known), ranked), nil
		}
		err = judgeErr
	}
	sort.SliceStable(checked, func(i, j int) bool { return checked[i].Score > checked[j].Score })
	return publisherSearchSelection(checked, known), err
}
