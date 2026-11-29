package posta

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"posta/internal/imgx"
	"posta/internal/jx"
)

// A complex independent result must describe every attachment, not just
// a remote preview. Only bounded public direct media URLs enter this lane.
func autopilotDirectComplexMembers(source string, post jx.M, at int64) ([]jx.M, bool) {
	date := jx.Int(post, "posted_at")
	if date <= 0 || date > at+300 || IsPostOutdated(date, at, 2) ||
		!autopilotPublicPostURL(jx.Str(post, "url"), false) ||
		!autopilotPostMatchesSource(source, post) || sourceReviewSensitive(post) ||
		jx.Bool(post, "advertising") || PostIsAdvertisement(post) || PostSearchIsAd(post) ||
		len(jx.List(post, "media")) > 0 || len(jx.Marshal(post)) > 32000 ||
		CandidatePostKey(post) == "" {
		return nil, false
	}
	album, complete := completePostAlbum(post)
	if !complete {
		return nil, false
	}
	if len(album) == 0 {
		if !PostItemHasVideo(post) || !autopilotPublicPostURL(jx.Str(post, "video"), true) {
			return nil, false
		}
		inventory := jx.Maps(post, "source_attachments")
		if len(inventory) > 0 && (len(inventory) != 1 || jx.Str(inventory[0], "kind") != "video" ||
			jx.Str(inventory[0], "video") != jx.Str(post, "video")) {
			return nil, false
		}
		album = []jx.M{{"image": ContentImageKey(post), "video": jx.Str(post, "video")}}
	}
	if len(album) > 10 {
		return nil, false
	}
	for _, m := range album {
		if sourceReviewSensitive(m) {
			return nil, false
		}
		image, video := jx.Str(m, "image"), jx.Str(m, "video")
		if video != "" && !autopilotPublicPostURL(video, true) {
			return nil, false
		}
		if (video == "" || image != "") && !autopilotPublicPostURL(image, true) {
			return nil, false
		}
	}
	return album, true
}

func autopilotDirectComplexInput(source string, post jx.M, at int64) bool {
	members, ok := autopilotDirectComplexMembers(source, post, at)
	if !ok || jx.Str(post, "image_local") != "" || jx.Str(post, "video_local") != "" {
		return false
	}
	for _, m := range append(members, jx.Maps(post, "gallery")...) {
		if jx.Str(m, "image_local") != "" || jx.Str(m, "video_local") != "" {
			return false
		}
	}
	return true
}

func autopilotSafeDirectComplexHints(source string, posts []jx.M, at int64) []jx.M {
	var out []jx.M
	seen := map[string]bool{}
	for _, post := range posts {
		if len(out) >= autopilotPostHintLimit {
			break
		}
		if !autopilotDirectComplexInput(source, post, at) {
			continue
		}
		key := CandidatePostKey(post)
		if seen[key] {
			continue
		}
		seen[key] = true
		clean := jx.Copy(post)
		for _, k := range []string{"_inventory_rank", "_inventory_rank_for", "phash", "repeat_file_hashes"} {
			delete(clean, k)
		}
		out = append(out, clean)
	}
	return out
}

func directMediaCacheMatches(local, kind, hash string, exts ...string) bool {
	if len(hash) != 64 {
		return false
	}
	if _, err := hex.DecodeString(hash); err != nil {
		return false
	}
	for _, ext := range exts {
		if filepath.Base(local) == MediaCacheName("autopilot:"+kind+":"+hash, ext) {
			return true
		}
	}
	return false
}

func autopilotDirectComplexProof(source string, post, analysis jx.M, at int64) bool {
	members, ok := autopilotDirectComplexMembers(source, post, at)
	if !ok || !jx.Bool(analysis, "media_evidence_complete") ||
		!autopilotMediaEvidenceComplete(post, analysis) {
		return false
	}
	hashes := jx.Strs(post, "repeat_file_hashes")
	posters := jx.Strs(analysis, "direct_poster_hashes")
	if len(hashes) != len(members) || len(posters) != len(members) {
		return false
	}
	if len(members) == 1 {
		if !jx.Bool(analysis, "direct_video_assessed") {
			return false
		}
		members[0]["image_local"], members[0]["video_local"] = post["image_local"], post["video_local"]
	} else if !jx.Bool(analysis, "direct_album_assessed") ||
		jx.Str(analysis, "album_input_key") != autopilotAlbumInputKey(post, members) {
		return false
	}
	if jx.Str(members[0], "image_local") != jx.Str(post, "image_local") ||
		jx.Str(members[0], "video_local") != jx.Str(post, "video_local") {
		return false
	}
	for i, m := range members {
		if !directMediaCacheMatches(jx.Str(m, "image_local"), "image", posters[i], "jpg", "png", "gif", "webp", "bmp") {
			return false
		}
		if jx.Str(m, "video") != "" {
			if !directMediaCacheMatches(jx.Str(m, "video_local"), "video", hashes[i], "mp4", "webm") {
				return false
			}
		} else if hashes[i] != posters[i] || jx.Str(m, "video_local") != "" {
			return false
		}
	}
	return true
}

// The normalised gallery may be new (for a parser's bare images list).
// Restore the exact input representation for revision comparison only
// after checking every ordered member differs solely in local cache paths.
func autopilotDirectOriginalRepresentation(input, saved, analysis jx.M) jx.M {
	if !jx.Bool(analysis, "direct_album_assessed") {
		return saved
	}
	before, ok := completePostAlbum(input)
	after, complete := completePostAlbum(saved)
	if !ok || !complete || len(before) < 2 || len(before) != len(after) {
		return nil
	}
	for i, member := range after {
		member = jx.Copy(member)
		delete(member, "image_local")
		delete(member, "video_local")
		if !bytes.Equal(jx.Marshal(before[i]), jx.Marshal(member)) {
			return nil
		}
	}
	out := jx.Copy(saved)
	if original, exists := input["gallery"]; exists {
		out["gallery"] = original
	} else {
		delete(out, "gallery")
	}
	return out
}

type preparedAutopilotMedia struct {
	files []autopilotAlbumFile
	frames [][]byte
	counts []int
	observation string
}

// Validate the full correspondence between attachments and editorial frames.
func preparedAutopilotMediaValid(members []jx.M, p preparedAutopilotMedia) bool {
 if len(members)==0 || len(p.files)!=len(members) || len(p.counts)!=len(members) || len(p.observation)>60000 {return false}
 offset,total:=0,0
 for i,m:=range members {
  f,n:=p.files[i],p.counts[i]
  if n<1 || n>2 || offset+n>len(p.frames) || !bytes.Equal(f.image,p.frames[offset]) {return false}
  if jx.Str(m,"video")=="" {
   if n!=1 || len(f.video)!=0 {return false}
  } else {
   if strings.TrimSpace(p.observation)=="" || len(f.video)==0 || len(f.video)>publicClassificationVideoMaxBytes {return false}
   if mime:=http.DetectContentType(f.video);mime!="video/mp4" && mime!="video/webm" {return false}
  }
  for _,frame:=range p.frames[offset:offset+n] {if imgx.ValidateStatic(frame)!=nil {return false}}
  offset+=n
  total+=len(f.image)+len(f.video)
  if total>autopilotAlbumMaxBytes {return false}
 }
 return offset==len(p.frames)
}

// Both ordinary feed and direct media review use one exhaustive loader.
// Failure of even one member never yields a partial editorial verdict.
func prepareAutopilotMedia(ctx context.Context, post jx.M, members []jx.M,
	readImage func(jx.M)([]byte,error),
	readVideo func(string,string)([]byte,[][]byte,string,error)) (preparedAutopilotMedia,error) {
	var out preparedAutopilotMedia
	var observations []string
	total := 0
	if len(members)==0 || len(members)>10 { return out,nil }
	for i, member := range members {
		if err:=ctx.Err();err!=nil { return preparedAutopilotMedia{},err }
		var file autopilotAlbumFile
		var samples [][]byte
		if video:=jx.Str(member,"video");video!="" {
			data,frames,description,err:=readVideo(video,PostCaptionForAI(post))
			if err!=nil {return preparedAutopilotMedia{},err}
			if len(data)==0 || len(frames)==0 || strings.TrimSpace(description)=="" {return preparedAutopilotMedia{},nil}
			if len(data)>publicClassificationVideoMaxBytes {return preparedAutopilotMedia{},nil}
			if mime:=http.DetectContentType(data);mime!="video/mp4" && mime!="video/webm" {return preparedAutopilotMedia{},nil}
			file.video,file.image,samples=data,frames[0],frames
			observations=append(observations,fmt.Sprintf("Вложение %d (видео): %s",i+1,description))
		} else {
			data,err:=readImage(member)
			if err!=nil {return preparedAutopilotMedia{},err}
			file.image,samples=data,[][]byte{data}
		}
		if len(samples)>2 {samples=[][]byte{samples[0],samples[len(samples)-1]}}
		for _,frame:=range samples {
			if imgx.ValidateStatic(frame)!=nil {return preparedAutopilotMedia{},nil}
		}
		total+=len(file.image)+len(file.video)
		if total>autopilotAlbumMaxBytes {return preparedAutopilotMedia{},nil}
		out.files=append(out.files,file)
		out.frames=append(out.frames,samples...)
		out.counts=append(out.counts,len(samples))
	}
	out.observation=strings.Join(observations,"\n")
	if len(out.observation)>60000 {return preparedAutopilotMedia{},nil}
	return out,nil
}

func (a *App) saveAutopilotDirectComplexResult(ctx context.Context, job *autopilotJob, source string, input, analysis jx.M, prepared preparedAutopilotMedia) (bool,error) {
	if !validAutopilotPublicJob(job) || job.Scope!=autopilotAutoScope || job.Kind!=autopilotAutoKind ||
		!autopilotDirectComplexInput(source,input,time.Now().Unix()) {
		return false,nil
	}
	members,_:=autopilotDirectComplexMembers(source,input,time.Now().Unix())
	if !preparedAutopilotMediaValid(members,prepared) {return false,nil}
	post:=jx.Copy(input)
	analysis=jx.Copy(analysis)
	analysis["media_evidence_complete"]=true
	// These are trusted server-side proof fields, never model claims.
	delete(analysis,"direct_image_assessed")
	delete(analysis,"direct_album_assessed")
	delete(analysis,"direct_video_assessed")
	var stored []jx.M
	var hashes,posters []string
	type cacheFile struct {name string; data []byte}
	var writes []cacheFile
	for i, file:=range prepared.files {
		member:=jx.Copy(members[i])
		if imgx.ValidateStatic(file.image)!=nil {return false,nil}
		_,format,err:=image.DecodeConfig(bytes.NewReader(file.image))
		if err!=nil || imageExt[format]=="" {return false,nil}
		posterHash:=autopilotMediaDigest(file.image)
		name:=MediaCacheName("autopilot:image:"+posterHash,imageExt[format])
		member["image_local"]=a.Cfg.MediaURL+"/"+name
		writes=append(writes,cacheFile{name,file.image})
		hash:=posterHash
		if jx.Str(member,"video")!="" {
			if strings.TrimSpace(prepared.observation)=="" || len(file.video)==0 {return false,nil}
			ext:=""
			switch http.DetectContentType(file.video) {
			case "video/mp4": ext="mp4"
			case "video/webm": ext="webm"
			default: return false,nil
			}
			hash=autopilotMediaDigest(file.video)
			name=MediaCacheName("autopilot:video:"+hash,ext)
			member["video_local"]=a.Cfg.MediaURL+"/"+name
			writes=append(writes,cacheFile{name,file.video})
		} else if len(file.video)>0 {return false,nil}
		hashes=append(hashes,hash)
		posters=append(posters,posterHash)
		stored=append(stored,member)
	}
	post["image_local"],post["video_local"]=stored[0]["image_local"],jx.Str(stored[0],"video_local")
	post["repeat_file_hashes"]=hashes
	analysis["direct_poster_hashes"]=posters
	if len(members)>1 {
		post["gallery"]=stored
		analysis["direct_album_assessed"]=true
		analysis["album_members_assessed"]=len(members)
		analysis["album_input_key"]=autopilotAlbumInputKey(input,members)
	} else {
		analysis["direct_video_assessed"]=true
	}
	// Do not index a partial album observation. For an all-video album
	// every member has an independently obtained neutral description.
	neutral:=prepared.observation
	for _,member:=range members {if jx.Str(member,"video")=="" {neutral="";break}}
	u:=a.User(ctx,"",nil)
	if !autopilotDirectPostEligible(u,source,job.Topic,post,analysis,time.Now().Unix()) {return false,nil}
	return a.persistAutopilotDirectResult(ctx,job,source,input,post,analysis,func()error{
		for _,file:=range writes {
			if _,err:=a.MediaWrite(file.name,file.data);err!=nil {return err}
		}
		return nil
	},neutral)
}

const autopilotDirectComplexMaxPerRun = 1

func (a *App) autopilotAssessDirectComplex(ctx context.Context, job *autopilotJob, candidates []autopilotDirectCandidate) error {
	if !validAutopilotPublicJob(job) || a.LLM==nil {return nil}
	u:=a.User(ctx,"",nil)
	return a.autopilotAssessDirectComplexWith(ctx,job,candidates,func(post jx.M,members []jx.M)(preparedAutopilotMedia,error){
		return prepareAutopilotMedia(ctx,post,members,func(member jx.M)([]byte,error){
			data,_,err:=u.autopilotReadPostImage(jx.M{"image":ContentImageKey(member)})
			return data,err
		},u.readAutopilotAlbumVideo)
	},func(post jx.M,prepared preparedAutopilotMedia)(Analysis,error){
		analysis,_,err:=u.analyzeCandidateVision(prepared.frames,post,EmptyHistory(),job.Topic,nil,prepared.observation)
		return analysis,err
	})
}

func (a *App) autopilotAssessDirectComplexWith(ctx context.Context, job *autopilotJob, candidates []autopilotDirectCandidate,
	prepare func(jx.M,[]jx.M)(preparedAutopilotMedia,error),
	analyze func(jx.M,preparedAutopilotMedia)(Analysis,error)) error {
	if !validAutopilotPublicJob(job) || job.Scope!=autopilotAutoScope || job.Kind!=autopilotAutoKind ||
		a.LLM==nil || prepare==nil || analyze==nil {return nil}
	u:=a.User(ctx,"",nil)
	attempts,accepted,rejected:=0,0,0
	var firstErr error
	for _,c:=range candidates {
		if attempts>=autopilotDirectComplexMaxPerRun {break}
		if err:=ctx.Err();err!=nil {return err}
		if err:=autopilotBudgetError(ctx);err!=nil {firstErr=errors.Join(firstErr,err);break}
		post,source:=c.post,c.source
		if !autopilotDirectComplexInput(source,post,time.Now().Unix()) ||
			u.analysisPrivate(job.Topic,post) || a.publicContentExcluded(post) {continue}
		members,_:=autopilotDirectComplexMembers(source,post,time.Now().Unix())
		key:=CandidatePostKey(post)
		revision,err:=autopilotInputRevision(ctx,a.DB.Pool,post)
		if err!=nil {return err}
		var skip bool
		err=a.DB.Pool.QueryRow(ctx,`SELECT EXISTS(SELECT 1 FROM source_autopilot_overrides
			WHERE scope='public' AND topic_key=$1 AND source_id=$2 AND owner_id='' AND decision='excluded')
			OR EXISTS(SELECT 1 FROM public_posts p WHERE source_key=$2 AND post_key=$3 AND NOT
			(posta_autopilot_input_revision(p.data)=$4 AND `+publicEmbeddingSafeSQL+`))`,job.TopicKey,source,key,revision).Scan(&skip)
		if err!=nil {return err}
		if skip {continue}
		ready,err:=a.autopilotFeedResultReady(ctx,job,source,post,revision)
		if err!=nil {return err}
		if ready {continue}
		var raw,proof []byte
		err=a.DB.Pool.QueryRow(ctx,`SELECT post,analysis FROM source_autopilot_direct_results r
			WHERE scope=$1 AND topic_key=$2 AND source_id=$3 AND post_hash=$4 AND policy_version=$5
			AND assessed_at >= $6 AND `+autopilotDirectRevisionSQL+`=$7`,
			job.Scope,job.TopicKey,source,repeatDigest(key),TopicProfileVersion,time.Now().Add(-autopilotDirectMaxAge).Unix(),revision).Scan(&raw,&proof)
		if err!=nil && !errors.Is(err,pgx.ErrNoRows) {return err}
		if err==nil {
			p,v:=jx.Unmarshal(raw),jx.Unmarshal(proof)
			if autopilotDirectComplexProof(source,p,v,time.Now().Unix()) && autopilotSavedMediaReady(p,v,a.MediaExisting) {continue}
		}
		attempts++
		prepared,err:=prepare(post,members)
		if err!=nil {firstErr=errors.Join(firstErr,err);continue}
		if !preparedAutopilotMediaValid(members,prepared) {continue}
		var hashes []string
		for _,file:=range prepared.files {
			data:=file.image
			if len(file.video)>0 {data=file.video}
			hashes=append(hashes,autopilotMediaDigest(data))
		}
		seenKey:=autopilotDirectSeenKey(job.TopicKey,source,repeatDigest(key),revision,"complete-media",strings.Join(hashes,":"))
		var seen bool
		if a.KVGet(ctx,seenKey,&seen) && seen {continue}
		item:=post
		if len(members)>1 {item=jx.Merge(post,jx.M{"gallery":members,"_album_frame_counts":prepared.counts})}
		analysis,err:=analyze(item,prepared)
		if err!=nil {firstErr=errors.Join(firstErr,err);continue}
		if err:=autopilotBudgetError(ctx);err!=nil {firstErr=errors.Join(firstErr,err);break}
		if analysis==nil || jx.Bool(analysis,"tags_classification_pending") || jx.Str(analysis,"model")=="" || !validModelPercent(analysis["relevance"]) {continue}
		if _,ok:=analysis["advertising"].(bool);!ok {continue}
		if len(contentSafetyLabels(analysis["tags"]))==0 && u.contentAdmissionReason(analysis,item,job.Topic,AnalysisText(item))=="" {
			saved,err:=a.saveAutopilotDirectComplexResult(ctx,job,source,post,analysis,prepared)
			if err!=nil {return err}
			if saved {accepted++}
		} else {
			if err:=a.KVSet(contextWithAutopilotLease(ctx,job),seenKey,true,autopilotDirectMaxAge);err!=nil {return err}
			rejected++
		}
	}
	return errors.Join(firstErr,a.recordAutopilotDirectCounts(ctx,job,accepted,rejected))
}
