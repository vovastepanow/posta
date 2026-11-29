package posta

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"posta/internal/db"
	"posta/internal/jx"
)

// Experimental comparison only. An OR query is candidate retrieval, not
// a verdict. The production conjunction query remains the baseline until
// the measured recall/precision tradeoff is known.
const openEditorialLoosePilotSQL = `WITH lexemes AS (
	SELECT DISTINCT word FROM (
		SELECT unnest(tsvector_to_array(to_tsvector('pg_catalog.russian'::regconfig,$1))) AS word
		UNION ALL
		SELECT unnest(tsvector_to_array(to_tsvector('pg_catalog.english'::regconfig,$1))) AS word
	) stems WHERE length(word)>=3
), q AS (
	SELECT coalesce(string_agg(quote_literal(word),' | ' ORDER BY word),'')::tsquery AS terms FROM lexemes
)
SELECT p.platform,p.data FROM public_posts p CROSS JOIN q
WHERE p.source_key=ANY($2::text[]) AND posta_public_search_vector(p.data) @@ q.terms
AND ` + publicEmbeddingSafeSQL + `
ORDER BY ts_rank_cd(posta_public_search_vector(p.data),q.terms) DESC,
	p.last_seen DESC,p.source_key,p.post_key LIMIT $3`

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

func TestOpenRetrievalPilotUnknownIsNotNegative(t *testing.T) {
	a:=jx.M{"url":"https://example.org/a"}
	b:=jx.M{"url":"https://example.org/b"}
	c:=jx.M{"url":"https://example.org/c"}
	d:=jx.M{"url":"https://example.org/d"}
	rows:=[]publicInventoryCandidate{{PlatformRSS,a},{PlatformRSS,a},{PlatformRSS,c},{PlatformRSS,b}}
	s:=scoreOpenRetrievalPilot(rows,map[string]bool{CandidatePostKey(a):true,CandidatePostKey(b):false,CandidatePostKey(d):true},10)
	if s.Returned!=3 || s.Unjudged!=1 || s.RetrievedPositive!=1 || s.RetrievedNegative!=1 ||
		*s.KnownRecall!=0.5 || *s.KnownPrecision!=0.5 {t.Fatalf("bad retrieval metrics: %+v",s)}
}

// Evaluate the raw saved text only. Image captions from this historical
// cohort are not observations of the associated images. No synthetic
// translations, model calls, admission or freshness claim is made.
func TestOpenEditorialLexicalPilotPostgres(t *testing.T) {
	dsn:=os.Getenv("POSTA_TEST_PG")
	if dsn=="" {t.Skip("requires isolated PostgreSQL")}
	ctx,cancel:=context.WithTimeout(context.Background(),30*time.Second)
	defer cancel()
	d,err:=db.Open(ctx,dsn)
	if err!=nil {t.Fatal(err)}
	defer d.Close()
	if _,err=d.Migrate(ctx);err!=nil {t.Fatal(err)}
	a:=&App{DB:d}
	source:="rss:https://example.org/editorial-audit/"+randHex(8)
	defer d.Pool.Exec(context.Background(),"DELETE FROM public_posts WHERE source_key=$1",source)
	cases:=loadOpenPilot(t)
	labels:=map[string]map[string]bool{}
	var queries []string
	unique:=map[string]string{}
	var posts []jx.M
	for _,c:=range cases {
		p:=jx.M{"url":c.URL,"text":c.Text,"text_post":true}
		key:=CandidatePostKey(p)
		if old,ok:=unique[key];ok && old!=c.Text {t.Fatal("different snapshot at same candidate key")}
		if _,ok:=unique[key];!ok {posts=append(posts,p);unique[key]=c.Text}
		if labels[c.Topic]==nil {labels[c.Topic]=map[string]bool{};queries=append(queries,c.Topic)}
		labels[c.Topic][key]=*c.Want
	}
	a.storePublicPosts(ctx,PlatformRSS,source,posts)
	var count int
	if err=d.Pool.QueryRow(ctx,"SELECT count(*) FROM public_posts WHERE source_key=$1",source).Scan(&count);err!=nil || count!=len(unique) {t.Fatalf("fixture intake %d/%d: %v",count,len(unique),err)}
	report:=map[string]map[string]openRetrievalPilotScore{}
	for _,query:=range queries {
		strict,err:=inventoryBenchmarkRead(ctx,d.Pool,publicInventorySearchSQL,query,[]string{source},100)
		if err!=nil {t.Fatal(err)}
		loose,err:=inventoryBenchmarkRead(ctx,d.Pool,openEditorialLoosePilotSQL,query,[]string{source},100)
		if err!=nil {t.Fatal(err)}
		fused:=rankPublicInventory(strict,loose)
		known:=labels[query]
		report[query]=map[string]openRetrievalPilotScore{
			"strict_top10":scoreOpenRetrievalPilot(strict,known,10),
			"loose_top10":scoreOpenRetrievalPilot(loose,known,10),
			"fused_top10":scoreOpenRetrievalPilot(fused,known,10),
			"strict_all":scoreOpenRetrievalPilot(strict,known,100),
			"loose_all":scoreOpenRetrievalPilot(loose,known,100),
		}
		for name,s:=range report[query] {
			t.Logf("AUDIT_RETRIEVAL query=%q method=%s returned=%d known_positive=%d found_positive=%d found_negative=%d unjudged=%d",query,name,s.Returned,s.KnownPositive,s.RetrievedPositive,s.RetrievedNegative,s.Unjudged)
		}
	}
	if path:=strings.TrimSpace(os.Getenv("POSTA_OPEN_AUDIT_RETRIEVAL_RESULT"));path!="" {
		f,err:=os.OpenFile(path,os.O_CREATE|os.O_EXCL|os.O_WRONLY,0600)
		if err!=nil {t.Fatal(err)}
		defer f.Close()
		enc:=json.NewEncoder(f)
		enc.SetIndent("","  ")
		if err=enc.Encode(jx.M{"schema":1,"scope":"frozen_text_candidate_retrieval","unique_posts":len(unique),"known_pairs":len(cases),"queries":report});err!=nil {t.Fatal(err)}
	}
}
