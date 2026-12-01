package posta

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"posta/internal/config"
	"posta/internal/jx"
)

type publicInventoryCandidate struct {
	platform string
	post     jx.M
}

// Reciprocal rank fusion combines lexical and semantic ranks without assuming
// their scores share a scale. Candidates are never accepted by this score.
func rankPublicInventory(lists ...[]publicInventoryCandidate) []publicInventoryCandidate {
	type scored struct {
		c     publicInventoryCandidate
		score float64
	}
	var all []scored
	index := map[string]int{}
	for _, list := range lists {
		seen := map[string]bool{}
		for rank, c := range list {
			key := CandidatePostKey(c.post)
			if key == "" {
				key = ContentItemKey(c.post)
			}
			if key == "" || seen[key] {
				continue
			}
			seen[key] = true
			i, ok := index[key]
			if !ok {
				i = len(all)
				index[key] = i
				all = append(all, scored{c: c})
			}
			all[i].score += 1 / float64(60+rank+1)
		}
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].score > all[j].score })
	out := make([]publicInventoryCandidate, 0, min(len(all), 240))
	for _, r := range all[:min(len(all), 240)] {
		out = append(out, r.c)
	}
	return out
}

func fusePublicInventory(lists ...[]publicInventoryCandidate) map[string][]jx.M {
	out := map[string][]jx.M{}
	for _, r := range rankPublicInventory(lists...) {
		out[r.platform] = append(out[r.platform], r.post)
	}
	return out
}

// Search eligible public sources without requiring legacy topic labels.
func (u *U) searchPublicInventory(query string, sourceAllowed func(string) bool, variants ...string) map[string][]jx.M {
	if !u.TBool("public_open_search") {
		return nil
	}
	rankQuery := query
	query = normalizeSearchIntent(query)
	if query == "" || u.TopicIsRestricted(query) {
		return nil
	}
	var allowed []string
	for _, id := range u.publicEmbeddingSources() {
		if sourceAllowed(id) && u.UASourceBlocked(id, nil) == "" {
			allowed = append(allowed, id)
		}
	}
	// Directly verified posts can be searched without granting access to
	// the rest of an unapproved publisher's feed.
	blocked := append(u.directInventoryBlockedSources(), allowed...) // avoid counting the same lexical evidence twice
	// Keep the exact original wording and a small set of existing search
	// plan variants. No extra LLM call and no taxonomy required.
	terms := publicInventoryTerms(query, variants)
	ctx, cancel := context.WithTimeout(u.Ctx, 3*time.Second)
	defer cancel()
	// Keep most of the existing SQL budget for actual retrieval, even
	// when the independently assessed source snapshot is expensive.
	snapshotCtx, stopSnapshot := context.WithTimeout(ctx, time.Second)
	directSources := u.directInventorySearchSources(snapshotCtx, blocked, sourceAllowed)
	stopSnapshot()
	if len(allowed) == 0 && len(directSources) == 0 {
		return nil
	}
	lists := make([][]publicInventoryCandidate, 0, len(terms)+1)
	for _, term := range terms {
		if u.TopicIsRestricted(term) {
			continue
		}
		if len(allowed) > 0 {
			lists = append(lists, u.searchPublicLexical(ctx, term, allowed))
			lists = append(lists, u.searchPublicMedia(ctx, term, allowed))
			lists = append(lists, u.searchPublicFacets(ctx, term, allowed))
		}
		if len(directSources) > 0 {
			lists = append(lists, u.searchDirectPublicLexical(ctx, term, directSources, sourceAllowed))
			lists = append(lists, u.searchDirectPublicMedia(ctx, term, directSources, sourceAllowed))
			lists = append(lists, u.searchDirectPublicIndex(ctx, publicDirectFacetSearchSQL, term, directSources, sourceAllowed))
		}
		if ctx.Err() != nil {
			break
		}
	}
	// An empty conjunction must not end candidate retrieval. Use one
	// bounded disjunctive search of the explicit subject, within the same
	// SQL deadline. These candidates still require the full editorial intent.
	if ctx.Err() == nil && publicInventoryListsEmpty(lists) {
		if subject := publicInventoryRecallSubject(query); subject != "" && !u.TopicIsRestricted(subject) {
			if len(allowed) > 0 {
				lists = append(lists, u.searchPublicLexicalWith(ctx, publicInventoryFreshLooseSearchSQL, subject, allowed, 24))
			}
			if len(directSources) > 0 && ctx.Err() == nil {
				lists = append(lists, u.searchDirectPublicIndexWith(ctx, publicDirectInventoryLooseSearchSQL, subject, directSources, sourceAllowed, 24))
			}
		}
	}
	cancel()
	// One query embedding serves both the approved-source corpus and the
	// independently proven publications. Neither ranking is admission.
	model, vector := u.publicQueryEmbedding(query, allowed, directSources)
	if len(allowed) > 0 {
		lists = append(lists, u.searchPublicEmbeddingVector(model, vector, allowed))
		lists = append(lists, u.searchPublicVisual(query, allowed))
	}
	if len(directSources) > 0 {
		lists = append(lists, u.searchDirectPublicEmbeddingVector(model, vector, directSources, sourceAllowed))
	}
	out := map[string][]jx.M{}
	for i, candidate := range rankPublicInventory(lists...) {
		out[candidate.platform] = append(out[candidate.platform], withInventoryRank(candidate.post, rankQuery, i+1))
	}
	u.touchPublicInventory(out)
	return out
}

func (u *U) touchPublicInventory(posts map[string][]jx.M) {
	// Bounded and throttled writes: access is a cache-retention signal, not
	// a claim that the publication passed this query's editorial assessment.
	var sources, keys []string
	for _, list := range posts {
		for _, p := range list {
			if len(keys) >= 100 {
				break
			}
			source := ContentSourceKey(p)
			key := CandidatePostKey(p)
			if source != "" && key != "" {
				sources = append(sources, source)
				keys = append(keys, key)
			}
		}
	}
	if len(keys) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(u.Ctx, 300*time.Millisecond)
	defer cancel()
	_, _ = u.DB.Pool.Exec(ctx, `UPDATE public_posts p SET last_accessed=$3 FROM unnest($1::text[],$2::text[]) k(source_key,post_key)
	 WHERE p.source_key=k.source_key AND p.post_key=k.post_key AND p.last_accessed<$3-3600`, sources, keys, now())
}

func publicInventoryTerms(query string, variants []string) []string {
	var terms []string
	seen := map[string]bool{}
	for _, term := range append([]string{query}, variants...) {
		term = normalizeSearchIntent(term)
		key := strings.ToLower(term)
		if key != "" && !seen[key] {
			seen[key] = true
			terms = append(terms, term)
		}
		if len(terms) >= 4 {
			break
		}
	}
	return terms
}

func publicInventoryRecallSubject(query string) string {
	subject := normalizeSearchIntent(TopicBase(query))
	if len(strings.Fields(subject)) < 2 {
		return ""
	}
	return subject
}

func publicInventoryListsEmpty(lists [][]publicInventoryCandidate) bool {
	for _, list := range lists {
		if len(list) > 0 {
			return false
		}
	}
	return true
}

func (u *U) searchPublicLexical(ctx context.Context, query string, allowed []string) []publicInventoryCandidate {
	return u.searchPublicLexicalWith(ctx, publicInventoryFreshSearchSQL, query, allowed, 240)
}

func (u *U) searchPublicLexicalWith(ctx context.Context, sql, query string, allowed []string, limit int) []publicInventoryCandidate {
	rows, err := u.DB.Pool.Query(ctx, sql, query, allowed, limit, u.publicInventoryCutoff())
	var lexical []publicInventoryCandidate
	if err == nil {
		for rows.Next() {
			var platform string
			var raw []byte
			if err = rows.Scan(&platform, &raw); err != nil {
				break
			}
			if post := jx.Unmarshal(raw); post != nil {
				lexical = append(lexical, publicInventoryCandidate{platform, post})
			}
		}
		if err == nil {
			err = rows.Err()
		}
		rows.Close()
	}
	if err != nil && u.Ctx.Err() == nil && ctx.Err() == nil {
		u.Log("Общий текстовый индекс: %v", err)
	}
	return lexical
}

// Filter known expired dates before LIMIT. Unknown dates remain eligible,
// matching IsPostOutdated, and malformed historic JSON cannot abort a search.
const publicInventoryDateSQL = `(CASE WHEN coalesce(p.data->>'posted_at','') ~ '^[0-9]{1,18}$'
 THEN (p.data->>'posted_at')::bigint ELSE 0 END)`

func (u *U) publicInventoryCutoff() int64 {
	return now() - int64(u.TInt("content_max_age"))*config.DaySeconds
}

// Unwindowed SQL is also used by the frozen historical audit.
const publicInventorySearchBaseSQL = `WITH q AS (
	SELECT plainto_tsquery('pg_catalog.simple'::regconfig,$1)
		|| plainto_tsquery('pg_catalog.russian'::regconfig,$1)
		|| plainto_tsquery('pg_catalog.english'::regconfig,$1) AS terms
)
SELECT p.platform,p.data
FROM public_posts p CROSS JOIN q
WHERE p.source_key = ANY($2::text[])
	AND posta_public_search_vector(p.data) @@ q.terms
	AND ` + publicEmbeddingSafeSQL
const publicInventorySearchOrderSQL = `
ORDER BY ts_rank_cd(posta_public_search_vector(p.data),q.terms) DESC,
	p.last_seen DESC,p.source_key,p.post_key
LIMIT $3`
const publicInventorySearchSQL = publicInventorySearchBaseSQL + publicInventorySearchOrderSQL
const publicInventoryFreshSearchSQL = publicInventorySearchBaseSQL + ` AND ` + publicInventoryDateSQL + ` NOT BETWEEN 1 AND ($4::bigint-1)` + publicInventorySearchOrderSQL

// The same disjunctive candidate query is evaluated in the frozen editorial
// pilot. No user-supplied tsquery operators are executed: each lexeme is
// quoted independently after tokenization.
const publicInventoryLooseTermsSQL = `WITH lexemes AS (
	SELECT DISTINCT word FROM (
		SELECT unnest(tsvector_to_array(to_tsvector('pg_catalog.russian'::regconfig,$1))) AS word
		UNION ALL
		SELECT unnest(tsvector_to_array(to_tsvector('pg_catalog.english'::regconfig,$1))) AS word
	) stems WHERE length(word)>=3
), q AS (
	SELECT coalesce(string_agg(quote_literal(word),' | ' ORDER BY word),'')::tsquery AS terms FROM lexemes
)
`
const publicInventoryLooseSearchBaseSQL = publicInventoryLooseTermsSQL + `SELECT p.platform,p.data
FROM public_posts p CROSS JOIN q
WHERE p.source_key = ANY($2::text[])
	AND posta_public_search_vector(p.data) @@ q.terms
	AND ` + publicEmbeddingSafeSQL
const publicInventoryLooseSearchSQL = publicInventoryLooseSearchBaseSQL + publicInventorySearchOrderSQL
const publicInventoryFreshLooseSearchSQL = publicInventoryLooseSearchBaseSQL + ` AND ` + publicInventoryDateSQL + ` NOT BETWEEN 1 AND ($4::bigint-1)` + publicInventorySearchOrderSQL

// A verified direct result or a revision-bound neutral catalog description
// permits discovering this exact publication, never the rest of the source.
// Facets survive expiration of the original query's editorial assessment;
// the new query must still independently assess the post before delivery.
const publicDirectInventoryProofBaseSQL = publicEmbeddingSafeSQL + `
	AND (EXISTS (SELECT 1 FROM public_post_facets f WHERE f.source_key=p.source_key AND f.post_key=p.post_key)
	OR EXISTS (SELECT 1 FROM source_autopilot_direct_results r
		WHERE r.scope='public' AND r.source_id=p.source_key
		AND r.post_hash=encode(sha256(convert_to(p.post_key,'UTF8')),'hex')
		AND r.policy_version=$2 AND r.published_at >= $3 AND r.assessed_at >= $3
		AND posta_autopilot_input_revision(p.data)=` + autopilotDirectRevisionSQL + `
		AND NOT EXISTS (SELECT 1 FROM source_autopilot_overrides o
			WHERE o.scope='public' AND o.owner_id='' AND o.topic_key=r.topic_key
			AND o.source_id=r.source_id AND o.decision='excluded')))`

// The background indexer uses public exclusions; interactive retrieval
// additionally uses the request's allowed-source snapshot before LIMIT.
const publicDirectInventoryProofSQL = `NOT (p.source_key=ANY($5::text[])) AND ` + publicDirectInventoryProofBaseSQL
const publicDirectSearchProofSQL = `p.source_key=ANY($5::text[]) AND ` + publicDirectInventoryProofBaseSQL

const publicDirectInventorySearchSQL = `WITH q AS (
	SELECT plainto_tsquery('pg_catalog.simple'::regconfig,$1)
		|| plainto_tsquery('pg_catalog.russian'::regconfig,$1)
		|| plainto_tsquery('pg_catalog.english'::regconfig,$1) AS terms
)
SELECT p.source_key,p.platform,p.data
FROM public_posts p CROSS JOIN q
WHERE posta_public_search_vector(p.data) @@ q.terms
	AND ` + publicDirectSearchProofSQL + `
	AND ` + publicInventoryDateSQL + ` NOT BETWEEN 1 AND ($6::bigint-1)
ORDER BY ts_rank_cd(posta_public_search_vector(p.data),q.terms) DESC,
	p.last_seen DESC,p.source_key,p.post_key LIMIT $4`

const publicDirectInventoryLooseSearchSQL = publicInventoryLooseTermsSQL + `SELECT p.source_key,p.platform,p.data
FROM public_posts p CROSS JOIN q
WHERE posta_public_search_vector(p.data) @@ q.terms
	AND ` + publicDirectSearchProofSQL + `
	AND ` + publicInventoryDateSQL + ` NOT BETWEEN 1 AND ($6::bigint-1)
ORDER BY ts_rank_cd(posta_public_search_vector(p.data),q.terms) DESC,
	p.last_seen DESC,p.source_key,p.post_key LIMIT $4`

const publicDirectMediaSearchSQL = `WITH q AS (
	SELECT plainto_tsquery('pg_catalog.simple'::regconfig,$1)
		|| plainto_tsquery('pg_catalog.russian'::regconfig,$1)
		|| plainto_tsquery('pg_catalog.english'::regconfig,$1) AS terms
)
SELECT p.source_key,p.platform,p.data
FROM public_post_media_observations m JOIN public_posts p USING(source_key,post_key) CROSS JOIN q
WHERE posta_public_media_vector(m.description) @@ q.terms
	AND ` + publicDirectSearchProofSQL + `
	AND ` + publicInventoryDateSQL + ` NOT BETWEEN 1 AND ($6::bigint-1)
ORDER BY ts_rank_cd(posta_public_media_vector(m.description),q.terms) DESC,
	p.last_seen DESC,p.source_key,p.post_key LIMIT $4`

func (u *U) directInventoryBlockedSources() []string {
	blocked := []string{}
	catalog := u.Catalog()
	for _, kind := range CatalogKinds {
		for _, entry := range *catalog.List(kind.Kind) {
			if IsSourceFrozen(entry, 0) || sourceReviewSensitive(entry) || jx.Str(entry, "query") != "" {
				blocked = append(blocked, SourceIDFor(kind.Platform, strings.TrimLeft(strings.TrimSpace(jx.Str(entry, "id")), "@")))
			}
		}
	}
	return blocked
}

// Resolve the request's source policy once, before the ranking limit.
// An unavailable or partial snapshot must not widen the public search.
func (u *U) directInventorySearchSources(ctx context.Context, blocked []string, allowed func(string) bool) []string {
	cutoff := time.Now().Add(-autopilotDirectMaxAge).Unix()
	rows, err := u.DB.Pool.Query(ctx, `SELECT DISTINCT source_id FROM (
 SELECT source_id FROM source_autopilot_direct_results
 WHERE scope='public' AND policy_version=$1 AND published_at >= $2 AND assessed_at >= $2
 UNION SELECT source_key FROM public_post_facets
) candidates WHERE NOT (source_id=ANY($3::text[]))
ORDER BY source_id`, TopicProfileVersion, cutoff, blocked)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var sources []string
	for rows.Next() {
		var source string
		if err := rows.Scan(&source); err != nil {
			return nil
		}
		sources = append(sources, source)
	}
	err = rows.Err()
	rows.Close()
	if err != nil || ctx.Err() != nil {
		return nil
	}
	// Source policy may itself consult PostgreSQL. Return the connection
	// before invoking it, and reject incomplete snapshots on timeout.
	out := sources[:0]
	for _, source := range sources {
		if ctx.Err() != nil {
			return nil
		}
		if allowed(source) && u.UASourceBlocked(source, nil) == "" {
			out = append(out, source)
		}
	}
	if ctx.Err() != nil {
		return nil
	}
	return out
}

func (u *U) searchDirectPublicLexical(ctx context.Context, query string, sources []string, allowed func(string) bool) []publicInventoryCandidate {
	return u.searchDirectPublicIndex(ctx, publicDirectInventorySearchSQL, query, sources, allowed)
}

func (u *U) searchDirectPublicMedia(ctx context.Context, query string, sources []string, allowed func(string) bool) []publicInventoryCandidate {
	return u.searchDirectPublicIndex(ctx, publicDirectMediaSearchSQL, query, sources, allowed)
}

func (u *U) searchDirectPublicIndex(ctx context.Context, sql, query string, sources []string, allowed func(string) bool) []publicInventoryCandidate {
	return u.searchDirectPublicIndexWith(ctx, sql, query, sources, allowed, 120)
}

func (u *U) searchDirectPublicIndexWith(ctx context.Context, sql, query string, sources []string, allowed func(string) bool, limit int) []publicInventoryCandidate {
	rows, err := u.DB.Pool.Query(ctx, sql, query, TopicProfileVersion,
		time.Now().Add(-autopilotDirectMaxAge).Unix(), limit, sources, u.publicInventoryCutoff())
	if err != nil {
		return nil
	}
	return u.readDirectInventoryCandidates(ctx, rows, allowed)
}

// Both direct lexical/media and vector retrieval use the same policy.
// Read the bounded SQL result first so a cold policy lookup cannot
// recursively acquire a second connection while holding the first.
func (u *U) readDirectInventoryCandidates(ctx context.Context, rows pgx.Rows, allowed func(string) bool) []publicInventoryCandidate {
	defer rows.Close()
	type result struct {
		source    string
		candidate publicInventoryCandidate
	}
	var pending []result
	for rows.Next() {
		var source, platform string
		var raw []byte
		if err := rows.Scan(&source, &platform, &raw); err != nil {
			return nil
		}
		if post := jx.Unmarshal(raw); post != nil {
			pending = append(pending, result{source, publicInventoryCandidate{platform, post}})
		}
	}
	err := rows.Err()
	rows.Close()
	if err != nil || ctx.Err() != nil {
		return nil
	}
	var out []publicInventoryCandidate
	for _, r := range pending {
		if ctx.Err() != nil {
			return nil
		}
		if allowed(r.source) && u.UASourceBlocked(r.source, nil) == "" {
			out = append(out, r.candidate)
		}
	}
	if ctx.Err() != nil {
		return nil
	}
	return out
}
