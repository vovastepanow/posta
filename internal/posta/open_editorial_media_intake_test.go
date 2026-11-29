package posta

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"sort"
	"testing"
	"time"

	"posta/internal/imgx"
	"posta/internal/jx"
)

const (
	openAuditMediaPerStratum = 4
	openAuditMediaMaxRequests = 48
	openAuditMediaMaxBytes = 64 << 20
)

type openAuditMediaCandidate struct {
	Sample openAuditSample
	Post jx.M
}

type openAuditMediaResult struct {
	ID, Source, Platform, Kind, Outcome string
	ArticlePreview bool
	Members, StaticFiles, Requests, Bytes int
	HTTPStatuses []int
	Hashes []string
}

// The sample is fixed by source/ID before any media fetch. Select at most one
// post per source first, then fill the stratum. A failed file is not replaced
// with an easier post. Media availability is not an editorial relevance test.
func selectOpenAuditMedia(candidates []openAuditMediaCandidate) []openAuditMediaCandidate {
	var out []openAuditMediaCandidate
	for _,platform:=range []string{PlatformRSS,PlatformTelegram} {
		for _,kind:=range []string{"image","album"} {
			var group []openAuditMediaCandidate
			for _,c:=range candidates {
				if c.Sample.Platform==platform && c.Sample.Kind==kind && c.Sample.Fresh && !PostItemHasVideo(c.Post) {
					group=append(group,c)
				}
			}
			sort.Slice(group,func(i,j int)bool{return group[i].Sample.ID<group[j].Sample.ID})
			sources,used:=map[string]bool{},map[string]bool{}
			count:=0
			for _,c:=range group {
				if count>=openAuditMediaPerStratum {break}
				if sources[c.Sample.Source] {continue}
				out=append(out,c)
				sources[c.Sample.Source],used[c.Sample.ID]=true,true
				count++
			}
			for _,c:=range group {
				if count>=openAuditMediaPerStratum {break}
				if used[c.Sample.ID] {continue}
				out=append(out,c)
				used[c.Sample.ID]=true
				count++
			}
		}
	}
	return out
}

func TestOpenAuditMediaSelectionSpreadsSources(t *testing.T) {
	var candidates []openAuditMediaCandidate
	for i,src:=range []string{"a","a","a","a","b","c","d","e"} {
		id:=string(rune('a'+i))
		candidates=append(candidates,openAuditMediaCandidate{
			Sample:openAuditSample{ID:id,Source:src,Platform:PlatformRSS,Kind:"image",Fresh:true},
			Post:jx.M{"image":"https://example.org/"+id+".jpg"},
		})
	}
	candidates=append(candidates,openAuditMediaCandidate{Sample:openAuditSample{ID:"0",Source:"fresh-video",Platform:PlatformRSS,Kind:"album",Fresh:true},Post:jx.M{"video":"https://example.org/a.mp4"}})
	candidates=append(candidates,openAuditMediaCandidate{Sample:openAuditSample{ID:"1",Source:"stale",Platform:PlatformRSS,Kind:"image",Fresh:false}})
	got:=selectOpenAuditMedia(candidates)
	if len(got)!=4 {t.Fatalf("sample size %d",len(got))}
	for i,src:=range []string{"a","b","c","d"} {
		if got[i].Sample.Source!=src {t.Fatalf("source diversity lost: %v",got)}
	}
}

type openAuditMediaBudget struct {
	requests,bytes int
}

var errOpenAuditMediaBudget = errors.New("isolated media intake budget exhausted")

func probeOpenAuditMedia(ctx context.Context,u *U,c openAuditMediaCandidate,b *openAuditMediaBudget) openAuditMediaResult {
	row:=openAuditMediaResult{ID:c.Sample.ID,Source:c.Sample.Source,Platform:c.Sample.Platform,Kind:c.Sample.Kind,
		ArticlePreview:jx.Bool(c.Post,"article_source")&&!jx.Bool(c.Post,"rss_article_body"),Outcome:"not_attempted"}
	members,complete:=completePostAlbum(c.Post)
	if !complete || PostItemHasVideo(c.Post) {row.Outcome="incomplete_inventory";return row}
	if len(members)==0 {members=[]jx.M{c.Post}}
	row.Members=len(members)
	if ctx.Err()!=nil || b.requests>=openAuditMediaMaxRequests || b.bytes>=openAuditMediaMaxBytes {row.Outcome="audit_budget_or_deadline";return row}
	fetch:=func(raw string,opts FetchOpts)(FetchResult,error){
		left:=openAuditMediaMaxBytes-b.bytes
		if ctx.Err()!=nil || b.requests>=openAuditMediaMaxRequests || left<=0 {
			row.Outcome="audit_budget_or_deadline"
			return FetchResult{},errOpenAuditMediaBudget
		}
		// Respect the production per-file cap, plus a shared hard cap.
		opts.MaxBytes=min(opts.MaxBytes,int64(left))
		opts.Timeout=min(opts.Timeout,12*time.Second)
		if parsed,err:=url.Parse(raw);err==nil {
			HostThrottle(parsed.Hostname(),750*time.Millisecond)
		}
		b.requests++
		row.Requests++
		res,err:=u.FetchPublic(raw,opts)
		row.HTTPStatuses=append(row.HTTPStatuses,res.Status)
		// TooBig drops the body in FetchPublic, so debit the complete
		// reservation rather than counting a large rejected file as zero.
		n:=len(res.Bytes)
		if res.TooBig || res.Error!="" || err!=nil {n=max(n,int(opts.MaxBytes))}
		b.bytes+=n
		row.Bytes+=n
		switch {
		case res.Status==http.StatusUnauthorized || res.Status==http.StatusForbidden || res.Status==http.StatusTooManyRequests:
			row.Outcome="access_restricted"
		case res.TooBig:
			row.Outcome="file_too_large"
		case res.Status==http.StatusPartialContent:
			row.Outcome="partial_response"
		case err!=nil || res.Error!="":
			row.Outcome="transport_unavailable"
		}
		return res,err
	}
	read:=func(p jx.M)([]byte,error){
		body,_,err:=autopilotReadPostImage(p,fetch)
		if err!=nil {
			if row.Outcome=="not_attempted" {row.Outcome="file_unavailable_or_url_unverified"}
			return nil,err
		}
		if imgx.ValidateStatic(body)!=nil {
			row.Outcome="not_complete_static_image"
			return nil,nil
		}
		row.StaticFiles++
		row.Hashes=append(row.Hashes,autopilotMediaDigest(body))
		return body,nil
	}
	prepared,err:=prepareAutopilotMedia(ctx,c.Post,members,read,nil)
	if err==nil && len(prepared.files)==len(members) {
		row.Outcome="all_static_files_decoded"
	} else if row.Outcome=="not_attempted" {
		row.Outcome="incomplete_media"
	}
	return row
}

func runOpenAuditMediaIntake(t *testing.T,path string,candidates []openAuditMediaCandidate) {
	t.Helper()
	ctx,cancel:=context.WithTimeout(context.Background(),3*time.Minute)
	defer cancel()
	u:=(&App{}).User(ctx,"",nil)
	var rows []openAuditMediaResult
	budget:=openAuditMediaBudget{}
	counts:=map[string]int{}
	for _,c:=range selectOpenAuditMedia(candidates) {
		row:=probeOpenAuditMedia(ctx,u,c,&budget)
		rows=append(rows,row)
		counts[row.Outcome]++
		t.Logf("AUDIT_MEDIA id=%s platform=%s kind=%s members=%d decoded=%d requests=%d status=%s HTTP=%v",row.ID,row.Platform,row.Kind,row.Members,row.StaticFiles,row.Requests,row.Outcome,row.HTTPStatuses)
	}
	out,err:=os.OpenFile(path,os.O_CREATE|os.O_EXCL|os.O_WRONLY,0600)
	if err!=nil {t.Fatal(err)}
	defer out.Close()
	enc:=json.NewEncoder(out)
	enc.SetIndent("","  ")
	if err=enc.Encode(jx.M{"schema":1,"scope":"static_media_intake_only","target":4*openAuditMediaPerStratum,"selected":len(rows),
		"max_requests":openAuditMediaMaxRequests,"max_bytes":openAuditMediaMaxBytes,"requests":budget.requests,
		"charged_bytes":budget.bytes,"outcomes":counts,"rows":rows});err!=nil {t.Fatal(err)}
	t.Logf("AUDIT_MEDIA_TOTAL target=%d selected=%d requests=%d charged_bytes=%d outcomes=%v",4*openAuditMediaPerStratum,len(rows),budget.requests,budget.bytes,counts)
}
