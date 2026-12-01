package posta

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"posta/internal/config"
	"posta/internal/jx"
	"posta/internal/llm"
)

// Publisher retrieval documents contain several independent recent posts, not
// channel descriptions or the one historical hit returned by an external site.
// Each document remains tied to its publication URL.
type publisherCorpusItem struct {
	Candidate DiscoveryCandidate
	Posts     []jx.M
	Documents []string
	URLs      []string
	Sampled   int // includes unreadable and promotional posts in the recent window
	Scores    []float64
	Score     float64
	Status    string
}

const publisherRetrievalVersion = 3
const publisherSnapshotTTL = 24 * time.Hour
const publisherRetrievalMinimumScore = .6

var publisherRetrievalTagRE = regexp.MustCompile(`(^|\s)#[\p{L}\p{N}_]+`)

var publisherRetrievalLinkRE = regexp.MustCompile(`https?://\S+`)

// A short caption ending in a bot handle is commonly a referral teaser.
// It supplies no account of the attached image. A separate verified media
// description can still make that post assessable.
var publisherBotReferralRE = regexp.MustCompile(`(?i)(?:^|[[:space:][:punct:]])(?:@|https?://t\.me/)[a-z0-9_]{2,}bot(?:\?start=[^[:space:]]*)?[[:space:][:punct:]]*$`)

func publisherRetrievalDocuments(posts []jx.M, at int64) ([]string, []string, int) {
	recent := append([]jx.M(nil), posts...)
	sort.SliceStable(recent, func(i, j int) bool { return jx.Int(recent[i], "posted_at") > jx.Int(recent[j], "posted_at") })
	// Repeated footer/self-description is publisher metadata, not evidence
	// that independent publications discuss the same subject. Preserve each
	// first paragraph (the native title), remove only recurring body blocks.
	captionsByPost := make([]string, len(recent))
	repeats := map[string]int{}
	for i, p := range recent {
		caption := strings.TrimSpace(trimRunes(PostCaptionForAI(p), 5000))

		lines := strings.Split(caption, "\n")
		for n, line := range lines {
			if publisherBotReferralRE.MatchString(line) && len(sourceEmbeddingWords(line)) <= 12 {
				lines[n] = ""
				continue
			}
			line = publisherRetrievalLinkRE.ReplaceAllString(line, "")
			lines[n] = line
			withoutTags := publisherRetrievalTagRE.ReplaceAllString(line, " ")
			// Metadata-only tag lines are not content. Preserve prose and
			// programming directives such as #include <stdio.h>.
			if withoutTags != line && len(sourceEmbeddingWords(withoutTags)) == 0 {
				lines[n] = ""
			}
		}
		caption = strings.Join(lines, "\n")
		captionsByPost[i] = caption
		perPost := map[string]bool{}
		for _, block := range strings.Split(caption, "\n\n")[1:] {
			block = strings.TrimSpace(block)
			if len([]rune(block)) >= 30 && !perPost[block] {
				repeats[block]++
				perPost[block] = true
			}
		}
	}
	seenText, seenURL := map[string]bool{}, map[string]bool{}
	var captions, urls []string
	var sampled int
	hasFreshDocument := false
	for postIndex, post := range recent {
		published := jx.Int(post, "posted_at")
		url := strings.TrimSpace(jx.Str(post, "url"))
		if published <= 0 || published > at+300 || published < at-90*86400 || sourceReviewSensitive(post) || url == "" || seenURL[url] {
			continue
		}
		if sampled == 8 {
			break
		}
		sampled++
		seenURL[url] = true
		if jx.Bool(post, "text_incomplete") || jx.Bool(post, "media_incomplete") || PostIsAdvertisement(post) {
			continue
		}
		parts := strings.Split(captionsByPost[postIndex], "\n\n")
		unique := []string{parts[0]}
		for _, block := range parts[1:] {
			block = strings.TrimSpace(block)
			if repeats[block] >= 3 && repeats[block]*2 >= len(recent) {
				continue
			}
			unique = append(unique, block)
		}
		caption := strings.TrimSpace(strings.Join(unique, "\n\n") + "\n" + jx.Str(post, "retrieval_description"))
		if runes := []rune(caption); len(runes) > 420 {
			// A promotion or booking link often appears after an editorial intro.
			caption = string(runes[:270]) + " … " + string(runes[len(runes)-145:])
		}
		key := strings.ToLower(strings.Join(strings.Fields(caption), " "))
		if len([]rune(caption)) < 18 || len(sourceEmbeddingWords(caption)) < 3 || seenText[key] {
			continue
		}
		hasFreshDocument = hasFreshDocument || published >= at-config.ContentMaxAgeDays*86400
		seenText[key] = true
		captions = append(captions, caption)
		urls = append(urls, url)
	}
	if !hasFreshDocument {
		return nil, nil, sampled
	}
	return captions, urls, sampled
}

// One high-scoring post cannot conceal an unrelated feed. Scores
// rank retrieval candidates only; source probation and post admission remain.
func publisherConsistencyScore(scores []float64) (float64, bool) {
	if len(scores) < 3 {
		return 0, false
	}
	ordered := append([]float64(nil), scores...)
	sort.Sort(sort.Reverse(sort.Float64Slice(ordered)))
	median := ordered[len(ordered)/2]
	var top float64
	for _, v := range ordered[:min(3, len(ordered))] {
		top += v
	}
	return .75*median + .25*top/float64(min(3, len(ordered))), true
}

func publisherRetrievalQuery(topic, query string) string {
	if IsPreparedTopic(topic) {
		switch query {
		case "распаковка":
			return "распаковка покупок и посылок, автор открывает коробку и показывает товары"
		case "мемы":
			return "мемы, шуточные картинки, смешные подписи, подборки интернет-шуток"
		}
		return trimRunes(query, 900)
	}
	return trimRunes(topic, 900)
}

func (a *App) reservePublisherEmbedding(ctx context.Context) error {
	if a.DB == nil || a.LLM == nil {
		return errors.New("publisher semantic index unavailable")
	}
	limit := min(int64(64), int64(a.LLM.Settings().FreeDailyLimit)/10)
	if limit <= 0 {
		return errors.New("publisher semantic budget disabled")
	}
	if job, ok := ctx.Value(autopilotLeaseContextKey{}).(*autopilotJob); ok {
		return reserveAutopilotJobBudget(ctx, a.DB, job, randHex(16), "server", "publisher_retrieval_embedding", time.Now(), 1, limit)
	}
	return reserveAutopilotBudget(ctx, a.DB, randHex(16), "server", "publisher_retrieval_embedding", time.Now(), 1, limit)
}

func (a *App) publisherRetrievalVectors(ctx context.Context, query string, documents []string) ([]float64, map[string][]float64, string, error) {
	if a.LLM == nil && a.publisherEncoder == nil {
		return nil, nil, "", errors.New("publisher semantic model unavailable")
	}
	var target llm.Target
	if a.LLM != nil {
		target = a.LLM.SourceEmbeddingTarget()
	}
	if target.Empty() && a.publisherEncoder == nil {
		return nil, nil, "", errors.New("publisher semantic model not configured")
	}
	model := target.String()
	if a.publisherEncoder != nil {
		model = publisherLocalModel
	}
	vectors := map[string][]float64{}
	var missing []string
	seen := map[string]bool{}
	for _, text := range documents {
		if seen[text] {
			continue
		}
		seen[text] = true
		var raw []byte
		if a.CacheGet(ctx, sourceEmbeddingKey(model, text), &raw) {
			vectors[text] = unpackSourceEmbedding(raw)
		}
		if vectors[text] == nil {
			missing = append(missing, text)
		}
	}
	// Query/document encoding modes have separate cache namespaces.
	key := "publisher_retrieval_query:v2:" + repeatDigest(model+"\x00"+query)
	var raw []byte
	var q []float64
	if a.CacheGet(ctx, key, &raw) {
		q = unpackSourceEmbedding(raw)
	}
	if q == nil && query != "" {
		if a.publisherEncoder == nil {
			if err := a.reservePublisherEmbedding(ctx); err != nil {
				return nil, nil, model, err
			}
		}
		call, cancel := context.WithTimeout(llm.WithFreeOnly(ctx), 18*time.Second)
		var got []float64
		var err error
		if a.publisherEncoder != nil {
			var result [][]float64
			result, err = a.publisherEncoder.encode(call, "query", []string{query})
			if err == nil {
				got = result[0]
			}
		} else {
			got, err = a.LLM.EmbedSearchQuery(call, target, query)
		}
		cancel()
		if err != nil {
			return nil, nil, model, err
		}
		q = unpackSourceEmbedding(packSourceEmbedding(got))
		if q == nil {
			return nil, nil, model, errors.New("invalid publisher query vector")
		}
		a.CacheSet(ctx, key, packSourceEmbedding(got), sourceEmbeddingTTL)
	}
	// Gradual indexing keeps cold-start work bounded on small hosts. Native
	// query seeds are put first by rankPublisherCorpus; other posts follow
	// in subsequent background batches. Unknown vectors never become negatives.
	missing = missing[:min(96, len(missing))]
	for len(missing) > 0 {
		n := min(11, len(missing))
		batch := missing[:n]
		missing = missing[n:]
		if a.publisherEncoder == nil {
			if err := a.reservePublisherEmbedding(ctx); err != nil {
				return nil, nil, model, err
			}
		}
		call, cancel := context.WithTimeout(llm.WithFreeOnly(ctx), 18*time.Second)
		var got [][]float64
		var err error
		if a.publisherEncoder != nil {
			got, err = a.publisherEncoder.encode(call, "document", batch)
		} else {
			got, err = a.LLM.EmbedSource(call, target, batch)
		}
		cancel()
		if err != nil {
			return nil, nil, model, err
		}
		if len(got) != n {
			return nil, nil, model, errors.New("partial publisher vectors")
		}
		for i, text := range batch {
			packed := packSourceEmbedding(got[i])
			vectors[text] = unpackSourceEmbedding(packed)
			if vectors[text] == nil {
				return nil, nil, model, errors.New("invalid publisher document vector")
			}
			a.CacheSet(ctx, sourceEmbeddingKey(model, text), packed, sourceEmbeddingTTL)
		}
	}
	return q, vectors, model, nil
}

func (a *App) rankPublisherCorpus(ctx context.Context, topic, query string, items []publisherCorpusItem) ([]publisherCorpusItem, string, error) {
	items = append([]publisherCorpusItem(nil), items...) // ranks must not invalidate the caller's source indexes
	sort.SliceStable(items, func(i, j int) bool {
		return jx.Bool(items[i].Candidate.Info, "retrieval_seed") && !jx.Bool(items[j].Candidate.Info, "retrieval_seed")
	})
	var documents []string
	at := time.Now().Unix()
	for i := range items {
		items[i].Documents, items[i].URLs, items[i].Sampled = publisherRetrievalDocuments(items[i].Posts, at)
		if len(items[i].Documents) == 0 {
			items[i].Status = "insufficient_recent_publications"
			continue
		}
		documents = append(documents, items[i].Documents...)
	}
	if len(documents) == 0 {
		return items, "", nil
	}
	q, vectors, model, err := a.publisherRetrievalVectors(ctx, publisherRetrievalQuery(topic, query), documents)
	if err != nil {
		// Embeddings only order the shortlist. Native seeds and literal
		// content overlap can still be checked by the independent intent judge.
		if ctx.Err() != nil || autopilotBudgetError(ctx) != nil || errors.Is(err, errAutopilotLeaseLost) {
			return items, model, err
		}
		for i := range items {
			for _, doc := range items[i].Documents {
				if sourceEmbeddingLexicalMatch([]string{query, topic}, []string{doc}) {
					items[i].Score++
				}
			}
		}
		sort.SliceStable(items, func(i, j int) bool { return items[i].Score > items[j].Score })
		return items, "native+lexical", nil
	}
	// Remove the language-wide common component. Dense multilingual vectors
	// otherwise reward generic captions that are near almost every query.
	// The background is the multi-topic publication corpus, never labels or
	// a hand-written blacklist of authors/topics.
	center := make([]float64, len(q))
	count := 0
	for _, v := range vectors {
		if len(v) != len(center) {
			continue
		}
		for i, x := range v {
			center[i] += x
		}
		count++
	}
	if count >= 20 {
		for i := range center {
			center[i] /= float64(count)
		}
	} else {
		for i := range center {
			center[i] = 0
		}
	}
	centered := func(v []float64) []float64 {
		out := make([]float64, len(v))
		for i, x := range v {
			out[i] = x - center[i]
		}
		return unpackSourceEmbedding(packSourceEmbedding(out))
	}
	q = centered(q)
	for i := range items {
		if len(items[i].Documents) == 0 {
			continue
		}
		for _, text := range items[i].Documents {
			if len(vectors[text]) == 0 {
				items[i].Status = "not_indexed"
				items[i].Scores = nil
				break
			}
			score, ok := sourceEmbeddingCosine(q, centered(vectors[text]))
			if !ok {
				return items, model, fmt.Errorf("publisher vector space mismatch")
			}
			items[i].Scores = append(items[i].Scores, score)
		}
		if score, ok := publisherConsistencyScore(items[i].Scores); ok && items[i].Status != "not_indexed" {
			items[i].Score = score
			items[i].Status = "recalled"
		}
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].Status == "recalled" && items[j].Status != "recalled" {
			return true
		}
		if items[i].Status != "recalled" && items[j].Status == "recalled" {
			return false
		}
		return items[i].Score > items[j].Score
	})
	return items, model, nil
}

// Replay a frozen search cohort against the same content ranking used online.
// No publisher admissions or full post-analysis calls occur during the replay.
func (a *App) PublisherRetrievalReplay(ctx context.Context, topic, query string, feeds []jx.M) (jx.M, error) {
	var items []publisherCorpusItem
	for _, feed := range feeds {
		source := jx.Str(feed, "source")
		platform, id, _, ok := autopilotSourceParts(source)
		if !ok {
			continue
		}
		var posts []jx.M
		for _, p := range jx.Maps(feed, "recent_posts") {
			posts = append(posts, jx.M{"url": p["url"], "text": p["excerpt"], "posted_at": p["posted_at"]})
		}
		items = append(items, publisherCorpusItem{Candidate: DiscoveryCandidate{Platform: platform, ID: id, Info: jx.M{"title": jx.Str(feed, "name"), "retrieval_seed": contains(jx.ToStrs(feed["queries"]), query)}}, Posts: posts})
	}
	ranked, model, err := a.rankPublisherCorpus(ctx, topic, query, items)
	if err == nil {
		ranked, err = a.rerankPublisherCorpus(ctx, topic, query, ranked)
	}
	results := []jx.M{}
	for _, item := range ranked {
		source, _ := autopilotCandidateID(item.Candidate)
		results = append(results, jx.M{"source": source, "name": jx.Str(item.Candidate.Info, "title"), "score": item.Score, "eligible": len(publisherCandidateResults([]publisherCorpusItem{item}, nil, 1)) == 1, "similarities": item.Scores, "post_scores": item.Candidate.Info["publisher_post_scores"], "direct_matching_urls": item.Candidate.Info["publisher_direct_matching_urls"], "sampled": item.Sampled, "matching_urls": item.Candidate.Info["publisher_matching_urls"], "posts": len(item.URLs), "status": item.Status, "evidence_urls": item.URLs, "reason": item.Candidate.Info["publisher_retrieval_reason"], "matching_posts": item.Candidate.Info["publisher_matching_posts"]})
	}
	return jx.M{"topic": topic, "query": query, "model": model, "ranking": results}, err
}
