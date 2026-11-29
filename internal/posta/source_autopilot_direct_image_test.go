package posta

import (
	"bytes"
	"context"
	"os"
	"posta/internal/config"
	"posta/internal/db"
	"posta/internal/llm"
	"image"
	"image/gif"
	"image/png"
	"testing"
	"time"

	"posta/internal/jx"
)

func directImageTestBytes(t *testing.T) []byte {
	t.Helper()
	var raw bytes.Buffer
	if err := png.Encode(&raw, image.NewRGBA(image.Rect(0,0,16,16))); err != nil {t.Fatal(err)}
	return raw.Bytes()
}

func TestAutopilotDirectImageInputAndProof(t *testing.T) {
	at := time.Now().Unix()
	source := "telegram:marketing_digest"
	post := jx.M{"source_url":"https://t.me/marketing_digest","url":"https://t.me/marketing_digest/1",
		"posted_at":at,"image":"https://example.org/a.png","text":"caption"}
	if !autopilotDirectImageInput(source, post, at) {
		t.Fatal("safe single image was rejected")
	}
	for _, extra := range []jx.M{
		{"audio_declared":true}, {"video":"https://example.org/v.mp4"},
		{"media_incomplete":true}, {"text_incomplete":true},
		{"attachment_recovered":true}, {"fetched_via":"telegram_mtproto"},
		{"image":"https://example.org/a.png?token=private"},
		{"url":"https://t.me/another_digest/1"},
		{"images":[]string{"https://example.org/a.png","https://example.org/b.png"}},
		{"source_attachments":[]jx.M{{"kind":"photo","image":"https://example.org/b.png"}}},
	} {
		if autopilotDirectImageInput(source, jx.Merge(post,extra),at) {
			t.Fatalf("unsafe image input: %v",extra)
		}
	}
	hash := autopilotMediaDigest(directImageTestBytes(t))
	proof := jx.M{"direct_image_assessed":true,"media_evidence_complete":true}
	if autopilotDirectPostProof(source,post,proof,at) {t.Fatal("missing cache accepted")}
	post["repeat_file_hashes"]=[]string{hash}
	post["image_local"]="/media/"+MediaCacheName("autopilot:image:"+hash,"png")
	if !autopilotDirectPostProof(source,post,proof,at) {t.Fatal("complete direct proof rejected")}
	if autopilotDirectPostProof(source,post,jx.M{"media_evidence_complete":true},at) {t.Fatal("ordinary caption analysis accepted as direct image proof")}
	post["image_local"]="/media/"+MediaCacheName("other-content","png")
	if autopilotDirectPostProof(source,post,proof,at) {t.Fatal("unrelated cache accepted")}
}

func TestAutopilotDirectImageRequiresStaticDecodedBytes(t *testing.T) {
	raw := directImageTestBytes(t)
	if autopilotDirectImageExtension(raw)!="png" {t.Fatal("valid PNG rejected")}
	if autopilotDirectImageExtension(raw[:25])!="" {t.Fatal("truncated image accepted")}
	if autopilotDirectImageExtension(append(append([]byte(nil),raw...),[]byte("acTL")...))!="" {t.Fatal("animated PNG accepted")}
	var animated bytes.Buffer
	if err:=gif.Encode(&animated,image.NewRGBA(image.Rect(0,0,16,16)),nil);err!=nil{t.Fatal(err)}
	if autopilotDirectImageExtension(animated.Bytes())!="" {t.Fatal("GIF accepted as static image")}
}


func TestAutopilotDirectImageDeliversWithoutApprovedSourcePostgres(t *testing.T) {
	dsn:=os.Getenv("POSTA_AUTOPILOT_TEST_DSN")
	if dsn=="" {t.Skip("requires isolated database")}
	ctx:=context.Background()
	d,err:=db.Open(ctx,dsn)
	if err!=nil {t.Fatal(err)}
	defer d.Close()
	if _,err=d.Migrate(ctx);err!=nil {t.Fatal(err)}
	const topic="Проверка прямой доставки изображений"
	const source="telegram:direct_image_digest"
	const owner="autopilot-direct-image-owner"
	key:=autopilotTopicKey(topic)
	for _,table:=range []string{"source_autopilot_direct_results","source_autopilot_post_evidence","source_autopilot_content_results","source_autopilot_decisions","source_autopilot_sources","source_autopilot_jobs"} {
		if _,err=d.Pool.Exec(ctx,`DELETE FROM `+table+` WHERE scope='public' AND topic_key=$1`,key);err!=nil {t.Fatal(err)}
		defer d.Pool.Exec(ctx,`DELETE FROM `+table+` WHERE scope='public' AND topic_key=$1`,key)
	}
	defer d.Pool.Exec(ctx,`DELETE FROM users WHERE id=$1`,owner)
	defer d.Pool.Exec(ctx,`DELETE FROM source_autopilot_demands WHERE user_id=$1`,owner)
	a:=&App{DB:d,LLM:llm.NewRouter(llm.NewOllama("http://127.0.0.1:1"),llm.NewOpenRouter("","","","")),Cfg:config.Server{MediaDir:t.TempDir(),MediaURL:"/media"}}
	if err=a.LoadCatalog(ctx);err!=nil {t.Fatal(err)}
	if _,err=d.Pool.Exec(ctx,`INSERT INTO users(id,created_at) VALUES($1,0) ON CONFLICT DO NOTHING`,owner);err!=nil {t.Fatal(err)}
	if err=a.User(ctx,owner,nil).SaveSettings(jx.M{"topic":"Другая тема","active_sources_only":false,"topic_formats":jx.M{TopicNorm(topic):jx.M{"media":"optional"}}});err!=nil {t.Fatal(err)}
	if err=saveAutopilotDemand(ctx,d.Pool,owner,autopilotDemandSettings{Topic:topic,Mode:"auto",PostsPerDay:3,HorizonDays:2},time.Now().Unix());err!=nil {t.Fatal(err)}
	if err=a.reconcileAutopilotMode(ctx,true,"auto",autopilotAutoScope,autopilotAutoKind);err!=nil {t.Fatal(err)}
	job,err:=claimAutopilotJobKind(ctx,d.Pool,time.Now().Add(time.Second),time.Minute,autopilotAutoKind)
	if err!=nil || job==nil || job.TopicKey!=key {t.Fatalf("claim=%+v err=%v",job,err)}
	post:=jx.M{"source_url":"https://t.me/direct_image_digest","url":"https://t.me/direct_image_digest/1","posted_at":time.Now().Unix(),"text":"Содержательная иллюстрация к исследованию с результатами.","image":"https://example.org/a.png"}
	defer d.Pool.Exec(ctx,`DELETE FROM public_posts WHERE source_key=$1 AND post_key=$2`,source,CandidatePostKey(post))
	analysis:=jx.M{"advertising":false,"relevance":95,"topic_match":true,"model":"test","description":"Полезная иллюстрация","why_relevant":"Соответствует запросу","tags":[]any{},"format":"photo"}
	data:=directImageTestBytes(t)
	authors,bySource:=autopilotAssessablePostCandidatesWith(map[string][]jx.M{"telegram":{post}},time.Now().Unix(),24,0,autopilotSafeDirectImageHints)
	candidates:=autopilotInterleaveDirectPosts(authors,func(id string)[]jx.M{return bySource[id]},24)
	if len(candidates)!=1 {t.Fatalf("image not selected: %v",candidates)}
	fetches,models:=0,0
	fetch:=func(p jx.M)([]byte,error){fetches++;return data,nil}
	model:=func(p jx.M,b []byte)(Analysis,error){models++;if !bytes.Equal(b,data){t.Fatal("model received different bytes")};return analysis,nil}
	for i:=0;i<2;i++ {if err=a.autopilotAssessDirectImagesWith(ctx,job,candidates,fetch,model);err!=nil {t.Fatal(err)}}
	if fetches!=1 || models!=1 {t.Fatalf("duplicate assessment: fetch=%d model=%d",fetches,models)}
	var raw,proof []byte
	if err=d.Pool.QueryRow(ctx,`SELECT post,analysis FROM source_autopilot_direct_results WHERE topic_key=$1 AND source_id=$2`,key,source).Scan(&raw,&proof);err!=nil {t.Fatal(err)}
	saved:=jx.Unmarshal(raw)
	if !autopilotDirectPostProof(source,saved,jx.Unmarshal(proof),time.Now().Unix()) {t.Fatal("saved image proof invalid")}
	local:=jx.Str(saved,"image_local")
	if a.MediaExisting(local)=="" {t.Fatal("cache missing")}
	if a.removeUnreferencedMedia(ctx,local) {t.Fatal("garbage collector removed current direct image")}
	var indexed []byte
	if err=d.Pool.QueryRow(ctx,`SELECT data FROM public_posts WHERE source_key=$1 AND post_key=$2`,source,CandidatePostKey(post)).Scan(&indexed);err!=nil {t.Fatal(err)}
	if p:=jx.Unmarshal(indexed);jx.Str(p,"image")!=jx.Str(post,"image") || jx.Str(p,"image_local")!="" || p["relevance"]!=nil {t.Fatalf("inventory is not raw: %s",indexed)}
	var count int
	if err=d.Pool.QueryRow(ctx,`SELECT count(*) FROM source_autopilot_sources WHERE topic_key=$1`,key).Scan(&count);err!=nil || count!=0 {t.Fatalf("publisher auto-approved: %d %v",count,err)}
	// The starter buffer must count the same accepted item without requiring
	// an approved source, but never count a missing local file.
	if _,err=d.Pool.Exec(ctx,`INSERT INTO public_warm_profiles(topic_key,query,target) VALUES($1,$2,100)`,key,topic);err!=nil {t.Fatal(err)}
	defer d.Pool.Exec(ctx,`DELETE FROM public_warm_profiles WHERE topic_key=$1`,key)
	stats,err:=a.refreshPublicWarmSupply(ctx,job)
	if err!=nil || stats.Ready!=1 || stats.MissingMedia!=0 {t.Fatalf("direct image absent from ready supply: %+v %v",stats,err)}
	if err=os.Remove(a.MediaPath(local));err!=nil {t.Fatal(err)}
	stats,err=a.refreshPublicWarmSupply(ctx,job)
	if err!=nil || stats.Ready!=0 || stats.MissingMedia!=1 {t.Fatalf("missing image counted in ready supply: %+v %v",stats,err)}
	if _,err=a.MediaWrite(MediaCacheName("autopilot:image:"+autopilotMediaDigest(data),"png"),data);err!=nil {t.Fatal(err)}

	for i:=0;i<2;i++ {if err=a.deliverAutopilotDirectTopicContent(ctx,job);err!=nil {t.Fatal(err)}}
	if err=d.Pool.QueryRow(ctx,`SELECT count(*) FROM pool_items WHERE user_id=$1 AND data->>'image_local'=$2`,owner,local).Scan(&count);err!=nil || count!=1 {t.Fatalf("direct image delivery: %d %v",count,err)}
	// The same post may become part of a separately sampled publisher feed.
	if reused,err:=a.reuseDirectFeedAssessment(ctx,job,source,post);err!=nil || reused {t.Fatalf("unregistered source reused: %v %v",reused,err)}
	if _,err=d.Pool.Exec(ctx,`INSERT INTO source_autopilot_sources(scope,topic_key,source_id,state,policy_version,first_seen_at)
		VALUES('public',$1,$2,'probation',$3,$4)`,key,source,TopicProfileVersion,time.Now().Unix());err!=nil {t.Fatal(err)}
	for i:=0;i<2;i++ {
		// No network/model fixture here: the ordinary feed path has to reuse
		// the result before attempting to download the example.org image.
		if err=a.assessAutopilotPublicPosts(ctx,job,source,[]jx.M{post});err!=nil {t.Fatal(err)}
	}
	var reusedHash string
	if err=d.Pool.QueryRow(ctx,`SELECT content_hash FROM source_autopilot_post_evidence WHERE topic_key=$1 AND source_id=$2 AND eligible`,key,source).Scan(&reusedHash);err!=nil || reusedHash!="image:"+autopilotMediaDigest(data) {t.Fatalf("feed evidence: %q %v",reusedHash,err)}
	if err=d.Pool.QueryRow(ctx,`SELECT count(*) FROM source_autopilot_content_results WHERE topic_key=$1 AND source_id=$2`,key,source).Scan(&count);err!=nil || count!=1 {t.Fatalf("reused content: %d %v",count,err)}
 stats,err=a.refreshPublicWarmSupply(ctx,job)
 if err!=nil || stats.Ready!=1 || stats.Duplicates!=0 {t.Fatalf("two proofs mistaken for duplicate publications: %+v %v",stats,err)}
 if err=os.Remove(a.MediaPath(local));err!=nil {t.Fatal(err)}
 stats,err=a.refreshPublicWarmSupply(ctx,job)
 if err!=nil || stats.Ready!=0 || stats.MissingMedia!=1 {t.Fatalf("missing file counted twice: %+v %v",stats,err)}
 if _,err=a.MediaWrite(MediaCacheName("autopilot:image:"+autopilotMediaDigest(data),"png"),data);err!=nil {t.Fatal(err)}
	if reused,err:=a.reuseDirectFeedAssessment(ctx,job,source,jx.Merge(post,jx.M{"text":"changed caption"}));err!=nil || reused {t.Fatalf("edited post reused: %v %v",reused,err)}
	revision,err:=autopilotInputRevision(ctx,d.Pool,post)
	if err!=nil {t.Fatal(err)}
	if ready,err:=a.autopilotFeedResultReady(ctx,job,source,post,revision);err!=nil || !ready {t.Fatalf("feed result not reusable: %v %v",ready,err)}
	// Simulate an expired/absent independent search record. A matching
	// accepted feed result still prevents spending another model call.
	if _,err=d.Pool.Exec(ctx,`UPDATE source_autopilot_direct_results SET assessed_at=0 WHERE topic_key=$1 AND source_id=$2`,key,source);err!=nil {t.Fatal(err)}
	if err=a.autopilotAssessDirectImagesWith(ctx,job,candidates,fetch,model);err!=nil {t.Fatal(err)}
	if fetches!=1 || models!=1 {t.Fatal("feed result did not avoid repeated model call")}
	if _,err=d.Pool.Exec(ctx,`UPDATE source_autopilot_direct_results SET assessed_at=$3 WHERE topic_key=$1 AND source_id=$2`,key,source,time.Now().Unix());err!=nil {t.Fatal(err)}

	if _,err=d.Pool.Exec(ctx,`UPDATE source_autopilot_sources SET evidence=jsonb_build_object('full_recheck_at',$3::bigint) WHERE topic_key=$1 AND source_id=$2`,key,source,time.Now().Add(time.Hour).Unix());err!=nil {t.Fatal(err)}
	if reused,err:=a.reuseDirectFeedAssessment(ctx,job,source,post);err!=nil || reused {t.Fatalf("old generation reused: %v %v",reused,err)}
	if _,err=d.Pool.Exec(ctx,`UPDATE public_posts SET data=data||'{"media_incomplete":true}'::jsonb WHERE source_key=$1 AND post_key=$2`,source,CandidatePostKey(post));err!=nil {t.Fatal(err)}
	if err=a.autopilotAssessDirectImagesWith(ctx,job,candidates,fetch,model);err!=nil {t.Fatal(err)}
	if fetches!=1 || models!=1 {t.Fatal("outdated input reassessed")}
	verified,err:=a.autopilotVerifiedDirectSources(ctx,job,authors)
	if err!=nil || len(verified)!=0 {t.Fatalf("obsolete image nominated its source: %v %v",verified,err)}
}
