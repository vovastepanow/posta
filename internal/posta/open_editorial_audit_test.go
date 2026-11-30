package posta

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"posta/internal/db"
	"posta/internal/jx"
	"posta/internal/llm"
)

func TestServerEditorialAuditFixturesMatchCI(t *testing.T) {
	texts,images,data,err:=openEditorialAuditFixtures()
	if err!=nil {t.Fatal(err)}
	wantText:=loadOpenPilot(t)
	wantImages,wantData:=loadOpenImagePilot(t)
	if !jx.Equal(texts,wantText) || !jx.Equal(images,wantImages) {t.Fatal("server and CI labels differ")}
	for k,v:=range data {
		if autopilotMediaDigest(v)!=autopilotMediaDigest(wantData[k]) {t.Fatal("server and CI image differs")}
	}
	r:=newOpenEditorialAuditReport(texts,images,data,now())
	if r.TextMetrics.Total!=24 || r.ImageMetrics.Total!=10 || r.TextMetrics.Judged!=0 || r.ImageMetrics.Judged!=0 ||
		r.TextMetrics.Precision!=nil || r.ImageMetrics.Recall!=nil {
		t.Fatalf("incorrect initial audit: %+v %+v",r.TextMetrics,r.ImageMetrics)
	}
}

func TestServerEditorialAuditGate(t *testing.T) {
	calls:=0
	gate:=openEditorialAuditGate(&calls,2)
	ctx:=context.Background()
	for _,target:=range []llm.Target{
		llm.Off,
		{Provider:"openrouter",Model:"paid/model"},
		{Provider:"ollama",Model:"local"},
		{Provider:"other",Model:"model:free"},
	} {
		if gate(ctx,target)==nil || calls!=0 {t.Fatal("disallowed provider counted or authorized")}
	}
	cancelled,cancel:=context.WithCancel(ctx)
	cancel()
	if gate(cancelled,llm.FreeVision)==nil || calls!=0 {t.Fatal("cancelled call authorized")}
	for i:=0;i<2;i++ {if err:=gate(ctx,llm.FreeVision);err!=nil {t.Fatal(err)}}
	if gate(ctx,llm.FreeVision)==nil || calls!=2 {t.Fatal("attempt cap bypassed")}
}

// No real provider credentials. This exercises the complete server start,
// quota gate, persisted report, owner-neutral context and failure handling.
func TestServerEditorialAuditLifecyclePostgres(t *testing.T) {
	dsn:=os.Getenv("POSTA_TEST_PG")
	if dsn=="" {t.Skip("requires isolated PostgreSQL")}
	ctx,cancel:=context.WithTimeout(context.Background(),45*time.Second)
	defer cancel()
	d,err:=db.Open(ctx,dsn)
	if err!=nil {t.Fatal(err)}
	defer d.Close()
	if _,err=d.Migrate(ctx);err!=nil {t.Fatal(err)}
	defer d.Pool.Exec(context.Background(),"DELETE FROM kv WHERE key=$1",openEditorialAuditKey)
	if _,err=d.Pool.Exec(ctx,"DELETE FROM kv WHERE key=$1",openEditorialAuditKey);err!=nil {t.Fatal(err)}
	var calls atomic.Int32
	srv:=httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
		if r.URL.Path!="/chat/completions" {
			json.NewEncoder(w).Encode(jx.M{"data":[]any{}})
			return
		}
		calls.Add(1)
		var in struct{ Model string `json:"model"` }
		if err:=json.NewDecoder(r.Body).Decode(&in);err!=nil || !strings.HasSuffix(in.Model,":free") {
			t.Error("audit called nonfree model")
		}
		http.Error(w,"test provider unavailable",http.StatusUnauthorized)
	}))
	defer srv.Close()
	a:=&App{DB:d,Mem:NewMemCache(100),ctx:ctx}
	if err=a.LoadCatalog(ctx);err!=nil {t.Fatal(err)}
	a.LLM=llm.NewRouter(llm.NewOllama("http://127.0.0.1:1"),llm.NewOpenRouter(srv.URL,"test-secret-not-for-report","",""))
	settings:=llm.Preset("free")
	settings.DailyBudgetUSD=1
	settings.FreeDailyLimit=1
	settings.Roles[llm.RoleText]=llm.RoleConfig{Primary:llm.FreeVision,Fallback:llm.CloudFast}
	settings.Roles[llm.RoleAnalysis]=llm.RoleConfig{Primary:llm.FreeVision,Fallback:llm.CloudVision}
	a.LLM.LoadSettings=func()llm.Settings{return settings}
	day:="audit-test-"+randHex(8)
	defer d.Pool.Exec(context.Background(),"DELETE FROM kv WHERE key=$1","llm_free_used:"+day)
	a.LLM.ReserveFree=func(ctx context.Context,_ string,limit int)(int,error){return a.reserveLLMFree(ctx,day,limit)}
	// Simultaneous API requests must return the same durable claim.
	var wg sync.WaitGroup
	var ids [6]string
	for i:=range ids {
		wg.Add(1)
		go func(i int){
			defer wg.Done()
			r,err:=a.StartOpenEditorialAudit(ctx)
			if err!=nil {t.Error(err);return}
			ids[i]=r.RunID
		}(i)
	}
	wg.Wait()
	a.bg.Wait()
	for _,id:=range ids {if id=="" || id!=ids[0] {t.Fatalf("concurrent audit claims diverged: %v",ids)}}
	r:=a.OpenEditorialAuditStatus(ctx)
	if r.RunID!=ids[0] || r.Status!="partial" || r.Finished==0 || r.TextMetrics.Judged!=0 ||
		r.ImageMetrics.Judged!=0 || calls.Load()!=1 || KV(a,ctx,"llm_free_used:"+day,0)!=1 {
		t.Fatalf("failed provider did not remain unknown or quota exceeded: %+v calls=%d",r,calls.Load())
	}
	if strings.Contains(string(jx.Marshal(r)),"test-secret-not-for-report") {t.Fatal("secret leaked in report")}
	// An expired cooldown must allow another claim, while the old report
	// stays visible during the independent retention period.
	r.RetryAt=now()-1
	if err=a.saveOpenEditorialAudit(ctx,r);err!=nil {t.Fatal(err)}
	if got:=a.OpenEditorialAuditStatus(ctx);got.RunID!=r.RunID {t.Fatal("report disappeared with cooldown")}
	texts,images,data,err:=openEditorialAuditFixtures()
	if err!=nil {t.Fatal(err)}
	next:=newOpenEditorialAuditReport(texts,images,data,now())
	if ok,err:=a.claimOpenEditorialAudit(ctx,next);err!=nil || !ok {t.Fatalf("next claim: %v %v",ok,err)}
	r.Status="completed"
	if err=a.saveOpenEditorialAudit(ctx,r);err!=nil {t.Fatal(err)}
	if got:=a.OpenEditorialAuditStatus(ctx);got.RunID!=next.RunID || got.Status!="running" {t.Fatal("old worker overwrote current run")}

	// Even a server with no model or quota reservation service can run the
	// deterministic read-only retrieval baseline without paying a provider.
	next.RetryAt=now()-1
	if err=a.saveOpenEditorialAudit(ctx,next);err!=nil {t.Fatal(err)}
	a.LLM=nil
	baseline,err:=a.StartOpenEditorialAudit(ctx)
	if err!=nil {t.Fatal(err)}
	a.bg.Wait()
	got:=a.OpenEditorialAuditStatus(ctx)
	if got.RunID!=baseline.RunID || got.Status!="partial" || got.AttemptedCalls!=0 ||
		got.TextMetrics.Judged!=0 || got.ImageMetrics.Judged!=0 ||
		got.RetrievalStatus!="free_route_unavailable" || len(got.RetrievalRows)!=4 || calls.Load()!=1 {
		t.Fatalf("baseline-only audit unavailable or called provider: %+v",got)
	}
	for _,row:=range got.RetrievalRows {
		if row.Literal==nil || row.Planned!=nil {t.Fatalf("missing baseline or fabricated model result: %+v",row)}
	}
}
