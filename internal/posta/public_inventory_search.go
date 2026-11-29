package posta

import (
	"context"
	"sort"
	"strings"
	"time"

	"posta/internal/config"
	"posta/internal/jx"
)

type publicInventoryCandidate struct {
	platform string
	post jx.M
}

// Reciprocal rank fusion combines lexical and semantic ranks without assuming
// their scores share a scale. Candidates are never accepted by this score.
func rankPublicInventory(lists ...[]publicInventoryCandidate) []publicInventoryCandidate {
	type scored struct {
		c publicInventoryCandidate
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
	lists := make([][]publicInventoryCandidate, 0, len(terms)+1)
	for _, term := range terms {
		if u.TopicIsRestricted(term) {
			continue
		}
		if len(allowed) > 0 {
			lists = append(lists, u.searchPublicLexical(ctx, term, allowed))
			lists = append(lists, u.searchPublicMedia(ctx, term, allowed))
		}
		lists = append(lists, u.searchDirectPublicLexical(ctx, term, blocked, sourceAllowed))
		lists = append(lists, u.searchDirectPublicMedia(ctx, term, blocked, sourceAllowed))
		if ctx.Err() != nil {
			break
		}
	}
	cancel()
	// One query embedding serves both the approved-source corpus and the
	// independently proven publications. Neither ranking is admission.
	model, vector := u.publicQueryEmbedding(query)
	if len(allowed) > 0 {
		lists = append(lists, u.searchPublicEmbeddingVector(model, vector, allowed))
		lists = append(lists, u.searchPublicVisual(query, allowed))
	}
	lists = append(lists, u.searchDirectPublicEmbeddingVector(model, vector, blocked, sourceAllowed))
	out := map[string][]jx.M{}
	for i, candidate := range rankPublicInventory(lists...) {
		out[candidate.platform] = append(out[candidate.platform], withInventoryRank(candidate.post, rankQuery, i+1))
	}
	return out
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

func (u *U) searchPublicLexical(ctx context.Context, query string, allowed []string) []publicInventoryCandidate {
	rows, err := u.DB.Pool.Query(ctx, publicInventoryFreshSearchSQL, query, allowed, 240, u.publicInventoryCutoff())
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
const publicInventoryDateSQL = `(CASE WHEN coalesce(p.data->>'posted_at','') ~ '^[0-9]{1,18}`WITH q AS (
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

// A verified direct result is permission to discover this exact public post,
// not permission to search the entire source. An edit, expiration, or a
// public exclusion removes that proof immediately.
const publicDirectInventoryProofSQL = `NOT (p.source_key=ANY($5::text[]))
	AND ` + publicEmbeddingSafeSQL + `
	AND EXISTS (SELECT 1 FROM source_autopilot_direct_results r
		WHERE r.scope='public' AND r.source_id=p.source_key
		AND r.post_hash=encode(sha256(convert_to(p.post_key,'UTF8')),'hex')
		AND r.policy_version=$2 AND r.published_at >= $3 AND r.assessed_at >= $3
		AND posta_autopilot_input_revision(p.data)=` + autopilotDirectRevisionSQL + `
		AND NOT EXISTS (SELECT 1 FROM source_autopilot_overrides o
			WHERE o.scope='public' AND o.owner_id='' AND o.topic_key=r.topic_key
			AND o.source_id=r.source_id AND o.decision='excluded'))`

const publicDirectInventorySearchSQL = `WITH q AS (
	SELECT plainto_tsquery('pg_catalog.simple'::regconfig,$1)
		|| plainto_tsquery('pg_catalog.russian'::regconfig,$1)
		|| plainto_tsquery('pg_catalog.english'::regconfig,$1) AS terms
)
SELECT p.source_key,p.platform,p.data
FROM public_posts p CROSS JOIN q
WHERE posta_public_search_vector(p.data) @@ q.terms
	AND ` + publicDirectInventoryProofSQL + `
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
	AND ` + publicDirectInventoryProofSQL + `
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

func (u *U) searchDirectPublicLexical(ctx context.Context, query string, blocked []string, allowed func(string) bool) []publicInventoryCandidate {
	return u.searchDirectPublicIndex(ctx, publicDirectInventorySearchSQL, query, blocked, allowed)
}

func (u *U) searchDirectPublicMedia(ctx context.Context, query string, blocked []string, allowed func(string) bool) []publicInventoryCandidate {
	return u.searchDirectPublicIndex(ctx, publicDirectMediaSearchSQL, query, blocked, allowed)
}

func (u *U) searchDirectPublicIndex(ctx context.Context, sql, query string, blocked []string, allowed func(string) bool) []publicInventoryCandidate {
	rows, err := u.DB.Pool.Query(ctx, sql, query, TopicProfileVersion,
		time.Now().Add(-autopilotDirectMaxAge).Unix(), 120, blocked)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []publicInventoryCandidate
	for rows.Next() {
		var source, platform string
		var raw []byte
		if err := rows.Scan(&source, &platform, &raw); err != nil {
			return nil
		}
		if allowed(source) && u.UASourceBlocked(source, nil) == "" {
			if post := jx.Unmarshal(raw); post != nil {
				out = append(out, publicInventoryCandidate{platform, post})
			}
		}
	}
	if rows.Err() != nil {
		return nil
	}
	return out
}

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

// A verified direct result is permission to discover this exact public post,
// not permission to search the entire source. An edit, expiration, or a
// public exclusion removes that proof immediately.
const publicDirectInventoryProofSQL = `NOT (p.source_key=ANY($5::text[]))
	AND ` + publicEmbeddingSafeSQL + `
	AND EXISTS (SELECT 1 FROM source_autopilot_direct_results r
		WHERE r.scope='public' AND r.source_id=p.source_key
		AND r.post_hash=encode(sha256(convert_to(p.post_key,'UTF8')),'hex')
		AND r.policy_version=$2 AND r.published_at >= $3 AND r.assessed_at >= $3
		AND posta_autopilot_input_revision(p.data)=` + autopilotDirectRevisionSQL + `
		AND NOT EXISTS (SELECT 1 FROM source_autopilot_overrides o
			WHERE o.scope='public' AND o.owner_id='' AND o.topic_key=r.topic_key
			AND o.source_id=r.source_id AND o.decision='excluded'))`

const publicDirectInventorySearchSQL = `WITH q AS (
	SELECT plainto_tsquery('pg_catalog.simple'::regconfig,$1)
		|| plainto_tsquery('pg_catalog.russian'::regconfig,$1)
		|| plainto_tsquery('pg_catalog.english'::regconfig,$1) AS terms
)
SELECT p.source_key,p.platform,p.data
FROM public_posts p CROSS JOIN q
WHERE posta_public_search_vector(p.data) @@ q.terms
	AND ` + publicDirectInventoryProofSQL + `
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
	AND ` + publicDirectInventoryProofSQL + `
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

func (u *U) searchDirectPublicLexical(ctx context.Context, query string, blocked []string, allowed func(string) bool) []publicInventoryCandidate {
	return u.searchDirectPublicIndex(ctx, publicDirectInventorySearchSQL, query, blocked, allowed)
}

func (u *U) searchDirectPublicMedia(ctx context.Context, query string, blocked []string, allowed func(string) bool) []publicInventoryCandidate {
	return u.searchDirectPublicIndex(ctx, publicDirectMediaSearchSQL, query, blocked, allowed)
}

func (u *U) searchDirectPublicIndex(ctx context.Context, sql, query string, blocked []string, allowed func(string) bool) []publicInventoryCandidate {
	rows, err := u.DB.Pool.Query(ctx, sql, query, TopicProfileVersion,
		time.Now().Add(-autopilotDirectMaxAge).Unix(), 120, blocked)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []publicInventoryCandidate
	for rows.Next() {
		var source, platform string
		var raw []byte
		if err := rows.Scan(&source, &platform, &raw); err != nil {
			return nil
		}
		if allowed(source) && u.UASourceBlocked(source, nil) == "" {
			if post := jx.Unmarshal(raw); post != nil {
				out = append(out, publicInventoryCandidate{platform, post})
			}
		}
	}
	if rows.Err() != nil {
		return nil
	}
	return out
}
