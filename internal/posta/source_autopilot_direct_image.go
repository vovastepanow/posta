package posta

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"

	"github.com/jackc/pgx/v5"
	"image"
	"path/filepath"
	"time"

	"posta/internal/imgx"
	"posta/internal/jx"
)

// A conservative first independent media lane. A caption, thumbnail,
// unverified gallery, private download or animated image cannot qualify.
func autopilotDirectImageInput(source string, post jx.M, at int64) bool {
	date := jx.Int(post, "posted_at")
	if date <= 0 || date > at+300 || IsPostOutdated(date, at, 2) ||
		!autopilotPublicPostURL(jx.Str(post, "url"), false) ||
		!autopilotPostMatchesSource(source, post) ||
		!publicVisualSingleImage(post) || jx.Bool(post, "advertising") ||
		PostIsAdvertisement(post) || PostSearchIsAd(post) ||
		len(jx.List(post, "media")) > 0 || len(jx.Marshal(post)) > 16000 ||
		CandidatePostKey(post) == "" {
		return false
	}
	// A singleton attachment inventory must identify the exact image,
	// not merely assert that some photo exists.
	inventory := jx.Maps(post, "source_attachments")
	if len(inventory) > 0 && (len(inventory) != 1 || jx.Str(inventory[0], "kind") != "photo" ||
		jx.Str(inventory[0], "image") != ContentImageKey(post)) {
		return false
	}
	for _, member := range jx.Maps(post, "gallery") {
		if jx.Str(member, "image_local") != "" || jx.Str(member, "video_local") != "" {
			return false
		}
	}
	return true
}

// Only actual fully decoded static JPEG/PNG bytes qualify. In particular,
// animated GIF/WebP/APNG cannot be assessed from their first frame.
func autopilotDirectImageExtension(data []byte) string {
	if imgx.ValidateStatic(data) != nil {
		return ""
	}
	_, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || (format != "jpeg" && format != "png") {
		return ""
	}
	if format == "jpeg" {
		return "jpg"
	}
	return "png"
}

func autopilotDirectPostProof(source string, post, analysis jx.M, at int64) bool {
	if !PostItemHasMedia(post) {
		return len(autopilotSafePostHints(source, []jx.M{post}, at)) == 1
	}
	if jx.Bool(analysis, "direct_video_assessed") || jx.Bool(analysis, "direct_album_assessed") {
		return autopilotDirectComplexProof(source, post, analysis, at)
	}
	if !autopilotDirectImageInput(source, post, at) ||
		!jx.Bool(analysis, "direct_image_assessed") || !jx.Bool(analysis, "media_evidence_complete") {
		return false
	}
	hashes := jx.Strs(post, "repeat_file_hashes")
	if len(hashes) != 1 || len(hashes[0]) != 64 {
		return false
	}
	if _, err := hex.DecodeString(hashes[0]); err != nil {
		return false
	}
	name := filepath.Base(jx.Str(post, "image_local"))
	return name == MediaCacheName("autopilot:image:"+hashes[0], "jpg") ||
		name == MediaCacheName("autopilot:image:"+hashes[0], "png")
}

func (a *App) saveAutopilotDirectImageResult(ctx context.Context, job *autopilotJob, source string, input, analysis jx.M, image []byte) (bool, error) {
	if !validAutopilotPublicJob(job) || job.Scope != autopilotAutoScope || job.Kind != autopilotAutoKind ||
		!autopilotDirectImageInput(source, input, time.Now().Unix()) {
		return false, nil
	}
	ext := autopilotDirectImageExtension(image)
	if ext == "" {
		return false, nil
	}
	hash := autopilotMediaDigest(image)
	name := MediaCacheName("autopilot:image:"+hash, ext)
	post := jx.Copy(input)
	// The original primary URL and inventory are unchanged. Cache metadata
	// is excluded from the canonical input revision by PostgreSQL.
	post["image_local"] = a.Cfg.MediaURL + "/" + name
	post["phash"] = ImagePhash(image)
	post["repeat_file_hashes"] = []string{hash}
	analysis = jx.Copy(analysis)
	analysis["direct_image_assessed"], analysis["media_evidence_complete"] = true, true
	u := a.User(ctx, "", nil)
	if !autopilotDirectPostEligible(u, source, job.Topic, post, analysis, time.Now().Unix()) {
		return false, nil
	}
	return a.persistAutopilotDirectResult(ctx, job, source, input, post, analysis, func() error {
		_, err := a.MediaWrite(name, image)
		return err
	})
}


const autopilotDirectImageMaxPerRun = 2

func autopilotSafeDirectImageHints(source string, posts []jx.M, at int64) []jx.M {
	var out []jx.M
	seen := map[string]bool{}
	for _, post := range posts {
		if len(out) >= autopilotPostHintLimit { break }
		if !autopilotDirectImageInput(source, post, at) { continue }
		key := CandidatePostKey(post)
		if seen[key] { continue }
		seen[key] = true
		clean := jx.Copy(post)
		for _, k := range []string{"_inventory_rank","_inventory_rank_for","image_local","video_local","phash","repeat_file_hashes"} {
			delete(clean,k)
		}
		out = append(out,clean)
	}
	return out
}

func (a *App) autopilotAssessDirectImages(ctx context.Context, job *autopilotJob, candidates []autopilotDirectCandidate) error {
	if len(candidates)==0 || !validAutopilotPublicJob(job) { return nil }
	u := a.User(ctx,"",nil)
	if u.LLM==nil { return nil }
	return a.autopilotAssessDirectImagesWith(ctx,job,candidates,func(post jx.M)([]byte,error){
		// No fallback thumbnail: fetch the identified primary attachment.
		data,_,err := u.autopilotReadPostImage(jx.M{"image":ContentImageKey(post)})
		return data,err
	},func(post jx.M,data []byte)(Analysis,error){
		analysis,_,err := u.analyzeCandidateVision([][]byte{data},post,EmptyHistory(),job.Topic,nil)
		return analysis,err
	})
}

// Completed editorial negatives are cached by both input revision and exact
// image digest. A changed image at the same URL is not an old rejection.
func (a *App) autopilotAssessDirectImagesWith(ctx context.Context,job *autopilotJob,candidates []autopilotDirectCandidate,fetch func(jx.M)([]byte,error),analyze func(jx.M,[]byte)(Analysis,error)) error {
	if !validAutopilotPublicJob(job) || job.Scope!=autopilotAutoScope || job.Kind!=autopilotAutoKind || fetch==nil || analyze==nil { return nil }
	u:=a.User(ctx,"",nil)
	if u.LLM==nil { return nil }
	attempts,accepted,rejected:=0,0,0
	var firstErr error
	for _,c:=range candidates {
		if attempts>=autopilotDirectImageMaxPerRun { break }
		if ctx.Err()!=nil { return ctx.Err() }
		if err:=autopilotBudgetError(ctx);err!=nil { firstErr=errors.Join(firstErr,err);break }
		post,source:=c.post,c.source
		if !autopilotDirectImageInput(source,post,time.Now().Unix()) || u.analysisPrivate(job.Topic,post) || a.publicContentExcluded(post) { continue }
		key:=CandidatePostKey(post)
		hash:=repeatDigest(key)
		revision,err:=autopilotInputRevision(ctx,a.DB.Pool,post)
		if err!=nil {return err}
		var skip bool
		err=a.DB.Pool.QueryRow(ctx,`SELECT EXISTS(SELECT 1 FROM source_autopilot_overrides
			WHERE scope='public' AND topic_key=$1 AND source_id=$2 AND owner_id='' AND decision='excluded')
			OR EXISTS(SELECT 1 FROM public_posts p WHERE source_key=$2 AND post_key=$3 AND NOT
			(posta_autopilot_input_revision(p.data)=$4 AND `+publicEmbeddingSafeSQL+`))`,job.TopicKey,source,key,revision).Scan(&skip)
		if err!=nil{return err}
		if skip {continue}
		ready,err:=a.autopilotFeedResultReady(ctx,job,source,post,revision)
		if err!=nil {return err}
		if ready {continue}
		var oldPost,oldAnalysis []byte
		err=a.DB.Pool.QueryRow(ctx,`SELECT post,analysis FROM source_autopilot_direct_results r
			WHERE scope=$1 AND topic_key=$2 AND source_id=$3 AND post_hash=$4 AND policy_version=$5
			AND assessed_at >= $6 AND `+autopilotDirectRevisionSQL+`=$7`,job.Scope,job.TopicKey,source,hash,TopicProfileVersion,time.Now().Add(-autopilotDirectMaxAge).Unix(),revision).Scan(&oldPost,&oldAnalysis)
		if err!=nil && !errors.Is(err,pgx.ErrNoRows){return err}
		if err==nil {
			p,v:=jx.Unmarshal(oldPost),jx.Unmarshal(oldAnalysis)
			if autopilotDirectPostProof(source,p,v,time.Now().Unix()) && autopilotSavedMediaReady(p,v,a.MediaExisting){continue}
		}
		attempts++
		data,err:=fetch(post)
		if err!=nil { firstErr=errors.Join(firstErr,err);continue }
		if autopilotDirectImageExtension(data)=="" {continue}
		seenKey:=autopilotDirectSeenKey(job.TopicKey,source,hash,revision,"image",autopilotMediaDigest(data))
		var seen bool
		if a.KVGet(ctx,seenKey,&seen)&&seen {continue}
		analysis,err:=analyze(post,data)
		if err!=nil {firstErr=errors.Join(firstErr,err);continue}
		if err:=autopilotBudgetError(ctx);err!=nil {firstErr=errors.Join(firstErr,err);break}
		if analysis==nil || jx.Bool(analysis,"tags_classification_pending") || jx.Str(analysis,"model")=="" || analysis["relevance"]==nil {continue}
		if _,ok:=analysis["advertising"].(bool);!ok {continue}
		if len(contentSafetyLabels(analysis["tags"]))==0 && u.contentAdmissionReason(analysis,post,job.Topic,AnalysisText(post))=="" {
			saved,err:=a.saveAutopilotDirectImageResult(ctx,job,source,post,analysis,data)
			if err!=nil{return err}
			if saved {accepted++}
		} else {
			if err:=a.KVSet(contextWithAutopilotLease(ctx,job),seenKey,true,autopilotDirectMaxAge);err!=nil{return err}
			rejected++
		}
	}
	return errors.Join(firstErr,a.recordAutopilotDirectCounts(ctx,job,accepted,rejected))
}
