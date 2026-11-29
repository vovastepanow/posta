package posta

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"posta/internal/db"
	"posta/internal/jx"
	"posta/internal/llm"
)

type openPilotCase struct {
	ID, Topic, URL, Text, Reference, Note string
	Want *bool
}

type openPilotRow struct {
	ID          string `json:"id"`
	Topic       string `json:"topic"`
	TextHash    string `json:"text_sha256"`
	Expected    *bool  `json:"expected"`
	Accepted    *bool  `json:"accepted"`
	TopicMatch  *bool  `json:"topic_match"`
	Relevance   *int64 `json:"relevance"`
	Model       string `json:"model,omitempty"`
	Outcome     string `json:"outcome"`
}

type openPilotMetrics struct {
	Total, Labeled, Judged, TP, FP, TN, FN int
	UnknownPositive, UnknownNegative, Unlabeled int
	Coverage, Precision, Recall, F1, Accuracy, RecallIncludingUnknown *float64
}

func openPilotRatio(n,d int) *float64 {
	if d==0 {return nil}
	v:=float64(n)/float64(d)
	return &v
}

// A provider failure is not a negative verdict. Conditional recall is
// separately reported from conservative recall over all known positives.
func scoreOpenPilot(rows []openPilotRow) (openPilotMetrics,error) {
	m:=openPilotMetrics{Total:len(rows)}
	seen:=map[string]bool{}
	for _,r:=range rows {
		if r.ID=="" || seen[r.ID] {return m,errors.New("missing or duplicate case ID")}
		seen[r.ID]=true
		if r.Expected==nil {m.Unlabeled++;continue}
		m.Labeled++
		if r.Accepted==nil {
			if *r.Expected {m.UnknownPositive++} else {m.UnknownNegative++}
			continue
		}
		m.Judged++
		switch {
		case *r.Expected && *r.Accepted:m.TP++
		case !*r.Expected && *r.Accepted:m.FP++
		case !*r.Expected && !*r.Accepted:m.TN++
		default:m.FN++
		}
	}
	m.Coverage=openPilotRatio(m.Judged,m.Labeled)
	m.Precision=openPilotRatio(m.TP,m.TP+m.FP)
	m.Recall=openPilotRatio(m.TP,m.TP+m.FN)
	m.F1=openPilotRatio(2*m.TP,2*m.TP+m.FP+m.FN)
	m.Accuracy=openPilotRatio(m.TP+m.TN,m.Judged)
	m.RecallIncludingUnknown=openPilotRatio(m.TP,m.TP+m.FN+m.UnknownPositive)
	return m,nil
}

func TestOpenPilotScoreSeparatesAbstentions(t *testing.T) {
	yes,no:=true,false
	rows:=[]openPilotRow{
		{ID:"tp",Expected:&yes,Accepted:&yes},{ID:"fp",Expected:&no,Accepted:&yes},
		{ID:"tn",Expected:&no,Accepted:&no},{ID:"fn",Expected:&yes,Accepted:&no},
		{ID:"up",Expected:&yes},{ID:"un",Expected:&no},{ID:"unlabeled",Accepted:&yes},
	}
	m,err:=scoreOpenPilot(rows)
	if err!=nil || m.TP!=1 || m.TN!=1 || m.FP!=1 || m.FN!=1 || m.Judged!=4 || m.Labeled!=6 ||
		m.UnknownPositive!=1 || m.UnknownNegative!=1 || m.Unlabeled!=1 ||
		*m.Precision!=0.5 || *m.Recall!=0.5 || *m.F1!=0.5 || *m.Accuracy!=0.5 || *m.RecallIncludingUnknown!=1.0/3 {
		t.Fatalf("invalid metrics: %+v %v",m,err)
	}
	m,err=scoreOpenPilot([]openPilotRow{{ID:"unknown",Expected:&yes}})
	if err!=nil || m.Accuracy!=nil || m.Precision!=nil || m.Recall!=nil || m.F1!=nil || *m.Coverage!=0 || *m.RecallIncludingUnknown!=0 {
		t.Fatalf("unavailable model counted as decision: %+v %v",m,err)
	}
	if _,err=scoreOpenPilot(append(rows,rows[0]));err==nil {t.Fatal("duplicate case counted")}
}

func loadOpenPilot(t *testing.T) []openPilotCase {
	t.Helper()
	raw,err:=os.ReadFile("testdata/open_editorial_text_pilot.json")
	if err!=nil {t.Fatal(err)}
	var cases []openPilotCase
	if err=json.Unmarshal(raw,&cases);err!=nil {t.Fatal(err)}
	seen,pairs:=map[string]bool{},map[string]bool{}
	for _,c:=range cases {
		pair:=literalIntentKey(c.Topic)+"\x00"+c.URL
		if c.ID=="" || seen[c.ID] || pairs[pair] || c.Want==nil || c.Topic=="" || c.Reference=="" ||
			c.Note=="" || !autopilotPublicPostURL(c.URL,false) || c.Text=="" || runeLen(c.Text)>6000 {
			t.Fatalf("invalid frozen text case %q",c.ID)
		}
		seen[c.ID],pairs[pair]=true,true
	}
	return cases
}

func TestOpenPilotFrozenCases(t *testing.T) {
	cases:=loadOpenPilot(t)
	positive,negative:=map[string]int{},map[string]int{}
	for _,c:=range cases {
		if *c.Want {positive[c.Topic]++} else {negative[c.Topic]++}
	}
	if len(cases)!=24 || len(positive)!=4 || len(negative)!=4 {t.Fatal("unexpected pilot size")}
	for query,count:=range positive {
		if count!=3 || negative[query]!=3 {t.Fatalf("unbalanced pilot: %s",query)}
	}
}

// No production credentials, database or settings are loaded by this helper.
func openPilotUser(t *testing.T, key string, role llm.Role, limit int, attempts *int, status *string) *U {
	t.Helper()
	dsn:=os.Getenv("POSTA_OPEN_AUDIT_ISOLATED_DSN")
	if dsn=="" {*status="isolated_database_not_configured";t.Fatal(*status)}
	ctx,cancel:=context.WithTimeout(context.Background(),8*time.Minute)
	t.Cleanup(cancel)
	d,err:=db.Open(ctx,dsn)
	if err!=nil {*status="isolated_database_unavailable";t.Fatal(*status)}
	t.Cleanup(d.Close)
	if _,err=d.Migrate(ctx);err!=nil {*status="isolated_migration_failed";t.Fatal(*status)}
	settings:=llm.Preset("free")
	settings.FreeDailyLimit=limit
	settings.DailyBudgetUSD=0
	for r,rc:=range settings.Roles {
		rc.Primary,rc.Fallback=llm.Off,llm.Off
		if r==role {rc.Primary=llm.FreeVision}
		settings.Roles[r]=rc
	}
	router:=llm.NewRouter(llm.NewOllama("http://127.0.0.1:1"),llm.NewOpenRouter("https://openrouter.ai/api/v1",key,"Posta isolated editorial audit",""))
	router.LoadSettings=func()llm.Settings{return settings}
	router.ReserveFree=func(ctx context.Context,_ string,_ int)(int,error){
		if ctx.Err()!=nil{return *attempts,ctx.Err()}
		if *attempts>=limit{return *attempts,errors.New("audit free-call limit")}
		*attempts = *attempts + 1
		return *attempts,nil
	}
	a:=&App{DB:d,LLM:router,Mem:NewMemCache(100),ctx:ctx}
	if err=a.LoadCatalog(ctx);err!=nil {*status="isolated_catalog_failed";t.Fatal(*status)}
	return a.User(ctx,"",nil)
}

// This diagnostic uses actual production text prompts, JSON decoding,
// evidence validation and editorial admission on a frozen text representation.
// It does not pretend to have viewed an image or video behind a caption.
func TestOpenEditorialSnapshotPilot(t *testing.T) {
	path:=os.Getenv("POSTA_OPEN_AUDIT_RESULT")
	if path=="" {t.Skip("explicit audit only")}
	cases:=loadOpenPilot(t)
	rows:=make([]openPilotRow,len(cases))
	for i,c:=range cases {
		rows[i]=openPilotRow{ID:c.ID,Topic:c.Topic,TextHash:auditSHA256(c.Text),Expected:c.Want,Outcome:"not_attempted"}
	}
	attempts:=0
	status:="model_not_configured"
	// Report the complete denominator even on a missing key or provider failure.
	defer func(){
		m,err:=scoreOpenPilot(rows)
		if err!=nil {t.Fatal(err)}
		byQuery:=map[string]openPilotMetrics{}
		for _,c:=range cases {
			if _,ok:=byQuery[c.Topic];ok {continue}
			var group []openPilotRow
			for _,r:=range rows {if r.Topic==c.Topic {group=append(group,r)}}
			byQuery[c.Topic],err=scoreOpenPilot(group)
			if err!=nil {t.Fatal(err)}
		}
		out,err:=os.OpenFile(path,os.O_CREATE|os.O_EXCL|os.O_WRONLY,0600)
		if err!=nil {t.Fatal(err)}
		defer out.Close()
		enc:=json.NewEncoder(out)
		enc.SetIndent("","  ")
		if err=enc.Encode(jx.M{"schema":1,"scope":"frozen_text_snapshot_only","status":status,"model_target":llm.FreeVision.Model,
			"reserved_free_calls":attempts,"max_free_calls":12,"metrics":m,"by_query":byQuery,"rows":rows});err!=nil {t.Fatal(err)}
		t.Logf("AUDIT_PILOT status=%s cases=%d judged=%d TP=%d FP=%d TN=%d FN=%d unknown_positive=%d unknown_negative=%d calls=%d",status,m.Total,m.Judged,m.TP,m.FP,m.TN,m.FN,m.UnknownPositive,m.UnknownNegative,attempts)
	}()
	key:=strings.TrimSpace(os.Getenv("POSTA_OPEN_AUDIT_KEY"))
	if key=="" {
		for i:=range rows {rows[i].Outcome=status}
		return
	}
	u:=openPilotUser(t,key,llm.RoleText,12,&attempts,&status)
	ctx:=u.Ctx
	status="completed"
	for off:=0;off<len(cases); {
		if ctx.Err()!=nil || attempts>=12 {status="budget_or_time_limit";break}
		end:=off+1
		for end<len(cases) && cases[end].Topic==cases[off].Topic && end-off<6 {end++}
		texts:=make([]string,end-off)
		for i,c:=range cases[off:end] {texts[i]=c.Text}
		got,err:=u.AnalyzeTextBatch(texts,cases[off].Topic,EmptyHistory())
		if err!=nil {
			for i:=off;i<end;i++ {rows[i].Outcome="model_unavailable"}
			status="model_unavailable"
			break // avoid retry storms
		}
		for i,c:=range cases[off:end] {
			row:=&rows[off+i]
			row.Outcome="invalid_or_unverified_evidence"
			if i>=len(got) || got[i]==nil || !collectorTextEvidenceValid(got[i],c.Text) {continue}
			v:=got[i]
			if _,ok:=v["topic_match"].(bool);!ok {continue}
			match:=jx.Bool(v,"topic_match")
			score:=jx.Int(v,"relevance")
			item:=jx.M{"url":c.URL,"text":c.Text,"text_post":true}
			reason:=u.contentAdmissionReason(v,item,c.Topic,c.Text)
			accepted:=reason==""
			row.TopicMatch,row.Relevance,row.Accepted=&match,&score,&accepted
			row.Model=jx.Str(v,"model")
			row.Outcome="rejected"
			if accepted {row.Outcome="accepted"}
		}
		off=end
	}
}
