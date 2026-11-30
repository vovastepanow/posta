package posta

import (
	"context"
	"strings"

	"posta/internal/db"
	"posta/internal/jx"
)

type openRetrievalPilotScore struct {
	Returned, KnownPositive, KnownNegative, RetrievedPositive, RetrievedNegative, Unjudged int
	KnownRecall, KnownPrecision *float64
}

func scoreOpenRetrievalPilot(rows []publicInventoryCandidate,labels map[string]bool,k int) openRetrievalPilotScore {
	var s openRetrievalPilotScore
	for _,v:=range labels {if v {s.KnownPositive++} else {s.KnownNegative++}}
	seen:=map[string]bool{}
	for _,r:=range rows {
		key:=CandidatePostKey(r.post)
		if key=="" || seen[key] {continue}
		seen[key]=true
		s.Returned++
		if v,ok:=labels[key];!ok {s.Unjudged++} else if v {s.RetrievedPositive++} else {s.RetrievedNegative++}
		if s.Returned>=k {break}
	}
	s.KnownRecall=openPilotRatio(s.RetrievedPositive,s.KnownPositive)
	s.KnownPrecision=openPilotRatio(s.RetrievedPositive,s.RetrievedPositive+s.RetrievedNegative)
	return s
}


// The exact production lexical SELECT is executed against a small CTE, not
// inserted into the shared inventory. No temporary table or cache writes.
func openEditorialFrozenSearch(ctx context.Context,q db.Querier,posts []jx.M,term string) ([]publicInventoryCandidate,error) {
	return openEditorialFrozenSearchWith(ctx,q,posts,publicInventorySearchSQL,term,100)
}

func openEditorialFrozenSearchWith(ctx context.Context,q db.Querier,posts []jx.M,querySQL,term string,limit int) ([]publicInventoryCandidate,error) {
	const prefix = `WITH public_posts AS (
		SELECT 'audit'::text AS source_key,'RSS'::text AS platform,
			value->>'url' AS post_key,value AS data,0::bigint AS last_seen,
			'[]'::jsonb AS media_safety_review
		FROM jsonb_array_elements($4::jsonb)
	), `
	sql:=prefix+strings.TrimPrefix(querySQL,"WITH ")
	return inventoryBenchmarkRead(ctx,q,sql,term,[]string{"audit"},limit,jx.Marshal(posts))
}

// Replay the text-index path without a query-planning model. Exclude vector
// and media retrieval so the small frozen text cohort has a clear scope.
func openEditorialFrozenFallback(u *U,posts []jx.M,query string,literal []publicInventoryCandidate) ([]publicInventoryCandidate,error) {
	var lists [][]publicInventoryCandidate
	query=normalizeSearchIntent(query)
	plan:=queryPlanFallbackForMode(query,true)
	for _,term:=range publicInventoryTerms(query,topicInventoryVariants(query,plan,nil)) {
		if u.TopicIsRestricted(term) {continue}
		if term==query {lists=append(lists,literal);continue}
		rows,err:=openEditorialFrozenSearch(u.Ctx,u.DB.Pool,posts,term)
		if err!=nil {return nil,err}
		lists=append(lists,rows)
	}
	if subject:=publicInventoryRecallSubject(query); publicInventoryListsEmpty(lists) && subject!="" && !u.TopicIsRestricted(subject) {
		rows,err:=openEditorialFrozenSearchWith(u.Ctx,u.DB.Pool,posts,publicInventoryLooseSearchSQL,subject,24)
		if err!=nil {return nil,err}
		lists=append(lists,rows)
	}
	return rankPublicInventory(lists...),nil
}

type openEditorialRetrievalRow struct {
	Query string `json:"query"`
	Outcome string `json:"outcome"`
	Literal *openRetrievalPilotScore `json:"literal,omitempty"`
	Fallback *openRetrievalPilotScore `json:"fallback,omitempty"`
	Planned *openRetrievalPilotScore `json:"planned,omitempty"`
}

// Only the fixed labeled corpus enters these SELECTs. The model receives
// the query alone, never the expected labels or sample texts.
func runOpenEditorialRetrieval(u *U,cases []openPilotCase,stop func() bool,progress func([]openEditorialRetrievalRow)) string {
	var posts []jx.M
	var queries []string
	labels:=map[string]map[string]bool{}
	seen:=map[string]bool{}
	for _,c:=range cases {
		p:=jx.M{"url":c.URL,"text":c.Text,"text_post":true}
		key:=CandidatePostKey(p)
		if !seen[key] {posts=append(posts,p);seen[key]=true}
		if labels[c.Topic]==nil {labels[c.Topic]=map[string]bool{};queries=append(queries,c.Topic)}
		if c.Want!=nil {labels[c.Topic][key]=*c.Want}
	}
	rows:=make([]openEditorialRetrievalRow,len(queries))
	for i,q:=range queries {rows[i]=openEditorialRetrievalRow{Query:q,Outcome:"not_attempted"}}
	status:="completed"
	// Measure every deterministic baseline before the first provider call.
	// An unavailable model must not hide SQL retrieval results for later queries.
	for i,query:=range queries {
		if u.Ctx.Err()!=nil {status="budget_or_time_limit";break}
		row:=&rows[i]
		literal,err:=openEditorialFrozenSearch(u.Ctx,u.DB.Pool,posts,query)
		if err!=nil {row.Outcome="database_unavailable";status="partial";continue}
		base:=scoreOpenRetrievalPilot(literal,labels[query],10)
		row.Literal=&base
		fallback,err:=openEditorialFrozenFallback(u,posts,query,literal)
		if err!=nil {row.Outcome="database_unavailable";status="partial";continue}
		score:=scoreOpenRetrievalPilot(fallback,labels[query],10)
		row.Fallback=&score
	}
	progress(rows)
	modelUnavailable:=false
	for i,query:=range queries {
		if u.Ctx.Err()!=nil {status="budget_or_time_limit";break}
		row:=&rows[i]
		if row.Literal==nil || row.Fallback==nil {continue}
		if modelUnavailable {
			row.Outcome="model_unavailable"
			status="partial"
			progress(rows)
			continue
		}
		if stop() {row.Outcome="budget_or_model_unavailable";status="partial";progress(rows);continue}
		plan,ok:=u.querySearchPlanModel(query,query)
		if !ok {
			row.Outcome="model_unavailable"
			status="partial"
			modelUnavailable=true
			progress(rows)
			continue
		}
		plan=queryPlanIncludeOriginal(query,plan)
		var lists [][]publicInventoryCandidate
		failed:=false
		for _,term:=range publicInventoryTerms(query,queryPlanInventoryVariants(plan)) {
			found,err:=openEditorialFrozenSearch(u.Ctx,u.DB.Pool,posts,term)
			if err!=nil {failed=true;break}
			lists=append(lists,found)
		}
		if failed {row.Outcome="database_unavailable";status="partial";continue}
		planned:=scoreOpenRetrievalPilot(rankPublicInventory(lists...),labels[query],10)
		row.Planned=&planned
		row.Outcome="completed"
		progress(rows)
	}
	progress(rows)
	return status
}
