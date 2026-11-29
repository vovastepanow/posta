package posta

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"posta/internal/imgx"
	"posta/internal/jx"
	"posta/internal/llm"
)

type openImagePilotCase struct {
	ID, Topic, URL, Image, Caption, Note, Reference string
	Want *bool
}

type openImagePilotRow struct {
	openPilotRow
	ImageHash string `json:"image_sha256"`
	Safety []string `json:"safety,omitempty"`
	Advertising *bool `json:"advertising"`
}

func loadOpenImagePilot(t *testing.T) ([]openImagePilotCase,map[string][]byte) {
	t.Helper()
	raw,err:=os.ReadFile("testdata/open_editorial_image_pilot.json")
	if err!=nil {t.Fatal(err)}
	var cases []openImagePilotCase
	if err=json.Unmarshal(raw,&cases);err!=nil {t.Fatal(err)}
	seen,pairs:=map[string]bool{},map[string]bool{}
	data:=map[string][]byte{}
	for _,c:=range cases {
		pair:=literalIntentKey(c.Topic)+"\x00"+c.URL
		if c.ID=="" || seen[c.ID] || pairs[pair] || c.Want==nil || c.Topic=="" || c.Note=="" || c.Reference=="" ||
			!autopilotPublicPostURL(c.URL,false) || filepath.Dir(c.Image)!="testdata/real_posts" ||
			filepath.Ext(c.Image)!=".jpg" {
			t.Fatalf("invalid visual case %q",c.ID)
		}
		seen[c.ID],pairs[pair]=true,true
		if data[c.Image]==nil {
			bytes,err:=os.ReadFile(c.Image)
			if err!=nil {t.Fatal(err)}
			if err=imgx.ValidateStatic(bytes);err!=nil {t.Fatalf("invalid frozen image %s",c.Image)}
			data[c.Image]=bytes
		}
	}
	return cases,data
}

func TestOpenImagePilotFrozenCases(t *testing.T) {
	cases,data:=loadOpenImagePilot(t)
	positive,negative:=map[string]int{},map[string]int{}
	for _,c:=range cases {
		if *c.Want {positive[c.Image]++} else {negative[c.Image]++}
	}
	if len(cases)!=10 || len(data)!=5 {t.Fatal("unexpected visual pilot size")}
	for image:=range data {
		if positive[image]!=1 || negative[image]!=1 {t.Fatalf("missing counterfactual query for %s",image)}
	}
}

// Actual saved image bytes and caption are submitted together through the
// current vision prompt and editorial gate. Labels are never model inputs.
// No claims about unseen attachments or about the current source are made.
func TestOpenEditorialImagePilot(t *testing.T) {
	path:=os.Getenv("POSTA_OPEN_AUDIT_IMAGE_RESULT")
	if path=="" {t.Skip("explicit isolated visual audit only")}
	cases,data:=loadOpenImagePilot(t)
	rows:=make([]openImagePilotRow,len(cases))
	for i,c:=range cases {
		rows[i]=openImagePilotRow{openPilotRow:openPilotRow{ID:c.ID,Topic:c.Topic,TextHash:auditSHA256(c.Caption),Expected:c.Want,Outcome:"not_attempted"},
			ImageHash:autopilotMediaDigest(data[c.Image])}
	}
	attempts:=0
	status:="model_not_configured"
	defer func(){
		var admission,semantic []openPilotRow
		for _,r:=range rows {
			admission=append(admission,r.openPilotRow)
			match:=r.openPilotRow
			match.Accepted=match.TopicMatch
			semantic=append(semantic,match)
		}
		metrics,err:=scoreOpenPilot(admission)
		if err!=nil {t.Fatal(err)}
		topicMetrics,err:=scoreOpenPilot(semantic)
		if err!=nil {t.Fatal(err)}
		out,err:=os.OpenFile(path,os.O_CREATE|os.O_EXCL|os.O_WRONLY,0600)
		if err!=nil {t.Fatal(err)}
		defer out.Close()
		enc:=json.NewEncoder(out)
		enc.SetIndent("","  ")
		if err=enc.Encode(jx.M{"schema":1,"scope":"frozen_single_image_and_caption","status":status,"model_target":llm.FreeVision.Model,
			"reserved_free_calls":attempts,"max_free_calls":10,"admission_metrics":metrics,"topic_match_metrics":topicMetrics,"rows":rows});err!=nil {t.Fatal(err)}
		t.Logf("AUDIT_IMAGE_PILOT status=%s cases=%d judged=%d TP=%d FP=%d TN=%d FN=%d calls=%d",status,metrics.Total,metrics.Judged,metrics.TP,metrics.FP,metrics.TN,metrics.FN,attempts)
	}()
	key:=strings.TrimSpace(os.Getenv("POSTA_OPEN_AUDIT_KEY"))
	if key=="" {
		for i:=range rows {rows[i].Outcome=status}
		return
	}
	u:=openPilotUser(t,key,llm.RoleAnalysis,10,&attempts,&status)
	status="completed"
	for i,c:=range cases {
		if u.Ctx.Err()!=nil || attempts>=10 {status="budget_or_time_limit";break}
		row:=&rows[i]
		item:=jx.M{"url":c.URL,"image":c.Image,"text":c.Caption,"text_post":false}
		v,_,err:=u.analyzeCandidateVision([][]byte{data[c.Image]},item,EmptyHistory(),c.Topic,nil)
		if err!=nil {
			row.Outcome="model_or_response_unavailable"
			status="model_or_response_unavailable"
			break
		}
		row.Outcome="invalid_or_unverified_evidence"
		if v==nil || jx.Bool(v,"tags_classification_pending") || jx.Str(v,"model")=="" || !validModelPercent(v["relevance"]) {continue}
		match,matchOK:=v["topic_match"].(bool)
		ad,adOK:=v["advertising"].(bool)
		if !matchOK || !adOK {continue}
		score:=jx.Int(v,"relevance")
		row.TopicMatch,row.Relevance,row.Advertising=&match,&score,&ad
		row.Model=jx.Str(v,"model")
		row.Safety=contentSafetyLabels(v["tags"])
		accepted:=len(row.Safety)==0 && u.contentAdmissionReason(v,item,c.Topic,AnalysisText(item))==""
		row.Accepted=&accepted
		row.Outcome="rejected"
		if accepted {row.Outcome="accepted"}
	}
}
