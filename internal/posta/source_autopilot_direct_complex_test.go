package posta

import (
 "bytes"
 "context"
 "image"
 "image/png"
 "os"
 "os/exec"
 "path/filepath"
 "testing"
 "time"

 "posta/internal/config"
 "posta/internal/db"
 "posta/internal/jx"
 "posta/internal/llm"
)

func TestAutopilotDirectComplexPostgres(t *testing.T) {
 dsn := os.Getenv("POSTA_AUTOPILOT_TEST_DSN")
 if dsn == "" { t.Skip("requires isolated database") }
 ctx := context.Background()
 d, err := db.Open(ctx, dsn)
 if err != nil { t.Fatal(err) }
 defer d.Close()
 if _, err = d.Migrate(ctx); err != nil { t.Fatal(err) }
 const topic = "Проверка прямой доставки альбомов"
 const source = "telegram:direct_complex_digest"
 const owner = "autopilot-direct-complex-owner"
 key := autopilotTopicKey(topic)
 for _, table := range []string{"source_autopilot_direct_results","source_autopilot_post_evidence","source_autopilot_content_results","source_autopilot_decisions","source_autopilot_sources","source_autopilot_jobs"} {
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
 post:=jx.M{"source_url":"https://t.me/direct_complex_digest","url":"https://t.me/direct_complex_digest/1","posted_at":time.Now().Unix(),"text":"Содержательное исследование с двумя иллюстрациями.","image":"https://example.org/a.png","images":[]string{"https://example.org/a.png","https://example.org/b.png"}}
 defer d.Pool.Exec(ctx,`DELETE FROM public_posts WHERE source_key=$1 AND post_key=$2`,source,CandidatePostKey(post))
 first:=directImageTestBytes(t)
 var second bytes.Buffer
 if err=png.Encode(&second,image.NewRGBA(image.Rect(0,0,17,16)));err!=nil {t.Fatal(err)}
 candidates:=[]autopilotDirectCandidate{{source:source,post:post}}
 if !autopilotDirectComplexInput(source,post,time.Now().Unix()) {t.Fatal("album not eligible")}
 models,prepares:=0,0
 prepare:=func(p jx.M,m []jx.M)(preparedAutopilotMedia,error){
  prepares++
  return prepareAutopilotMedia(ctx,p,m,func(member jx.M)([]byte,error){
   if jx.Str(member,"image")==jx.Str(post,"image") {return first,nil}
   if prepares==1 {return nil,nil}
   return second.Bytes(),nil
  },nil)
 }
 model:=func(p jx.M, b preparedAutopilotMedia)(Analysis,error){
  models++
  if len(b.frames)!=2 || !bytes.Equal(b.frames[0],first) || !bytes.Equal(b.frames[1],second.Bytes()) {t.Fatal("wrong album evidence")}
  return jx.M{"advertising":false,"relevance":95,"topic_match":true,"model":"test","description":"Две полезные иллюстрации","why_relevant":"Соответствует запросу","tags":[]any{},"format":"photo"},nil
 }
 for i:=0;i<3;i++ {if err=a.autopilotAssessDirectComplexWith(ctx,job,candidates,prepare,model);err!=nil {t.Fatal(err)}}
 if prepares!=2 || models!=1 {t.Fatalf("prepares=%d models=%d",prepares,models)}
 var raw,proof []byte
 var revision string
 if err=d.Pool.QueryRow(ctx,`SELECT post,analysis,input_revision FROM source_autopilot_direct_results WHERE topic_key=$1 AND source_id=$2`,key,source).Scan(&raw,&proof,&revision);err!=nil {t.Fatal(err)}
 original,err:=autopilotInputRevision(ctx,d.Pool,post)
 if err!=nil || revision!=original {t.Fatalf("original revision=%s stored=%s err=%v",original,revision,err)}
 saved:=jx.Unmarshal(raw)
 if !autopilotDirectPostProof(source,saved,jx.Unmarshal(proof),time.Now().Unix()) {t.Fatal("invalid proof")}
 gallery:=jx.Maps(saved,"gallery")
 if len(gallery)!=2 {t.Fatal("album collapsed")}
 for _,m:=range gallery {
  local:=jx.Str(m,"image_local")
  if a.MediaExisting(local)=="" || a.removeUnreferencedMedia(ctx,local) {t.Fatal("missing or unprotected album member")}
 }
 var count int
 if err=d.Pool.QueryRow(ctx,`SELECT count(*) FROM source_autopilot_sources WHERE topic_key=$1`,key).Scan(&count);err!=nil || count!=0 {t.Fatalf("source auto-approved: %d %v",count,err)}
 if _,err=d.Pool.Exec(ctx,`INSERT INTO public_warm_profiles(topic_key,query,target) VALUES($1,$2,100)`,key,topic);err!=nil {t.Fatal(err)}
 defer d.Pool.Exec(ctx,`DELETE FROM public_warm_profiles WHERE topic_key=$1`,key)
 stats,err:=a.refreshPublicWarmSupply(ctx,job)
 if err!=nil || stats.Ready!=1 {t.Fatalf("warm album: %+v %v",stats,err)}
 for i:=0;i<2;i++ {if err=a.deliverAutopilotDirectTopicContent(ctx,job);err!=nil {t.Fatal(err)}}
 if err=d.Pool.QueryRow(ctx,`SELECT count(*) FROM pool_items WHERE user_id=$1 AND jsonb_array_length(data->'gallery')=2`,owner).Scan(&count);err!=nil || count!=1 {t.Fatalf("album delivery: %d %v",count,err)}
 if err=os.Remove(a.MediaPath(jx.Str(gallery[1],"image_local")));err!=nil {t.Fatal(err)}
 stats,err=a.refreshPublicWarmSupply(ctx,job)
 if err!=nil || stats.Ready!=0 || stats.MissingMedia!=1 {t.Fatalf("missing member counted: %+v %v",stats,err)}
 if _,err=d.Pool.Exec(ctx,`UPDATE public_posts SET data=data||'{"media_incomplete":true}'::jsonb WHERE source_key=$1 AND post_key=$2`,source,CandidatePostKey(post));err!=nil {t.Fatal(err)}
 if err=a.autopilotAssessDirectComplexWith(ctx,job,candidates,prepare,model);err!=nil {t.Fatal(err)}
 if prepares!=2 || models!=1 {t.Fatal("obsolete revision reassessed")}

 // Exercise a separately discovered, actual MP4. Only the neutral video
 // observation and editorial model are injected; the database, cache,
 // search, delivery, and deduplication are real.
 ffmpeg,err:=exec.LookPath("ffmpeg")
 if err!=nil {t.Fatal("FFmpeg required for video delivery integration")}
 videoPath:=filepath.Join(t.TempDir(),"video.mp4")
 if output,err:=exec.Command(ffmpeg,"-v","error","-f","lavfi","-i","color=c=red:s=32x32:d=1","-c:v","mpeg4","-y",videoPath).CombinedOutput();err!=nil {t.Fatalf("video fixture: %s %v",output,err)}
 videoBytes,err:=os.ReadFile(videoPath)
 if err!=nil {t.Fatal(err)}
 video:=jx.M{"source_url":"https://t.me/direct_complex_digest","url":"https://t.me/direct_complex_digest/2","posted_at":time.Now().Unix(),"text":"Новая публикация с видео.","video":"https://example.org/v.mp4"}
 defer d.Pool.Exec(ctx,`DELETE FROM public_posts WHERE source_key=$1 AND post_key=$2`,source,CandidatePostKey(video))
 if !autopilotDirectComplexInput(source,video,time.Now().Unix()) {t.Fatal("coverless video not selected")}
 vCandidates:=[]autopilotDirectCandidate{{source:source,post:video}}
 vModels,vPrepares:=0,0
 vPrepare:=func(p jx.M,m []jx.M)(preparedAutopilotMedia,error){
  vPrepares++
  return prepareAutopilotMedia(ctx,p,m,nil,func(url,caption string)([]byte,[][]byte,string,error){
   if vPrepares==1 {return videoBytes,[][]byte{first},"",nil}
   return videoBytes,[][]byte{first,second.Bytes()},"Редкая нейтральная метка: спектрофотометрия.",nil
  })
 }
 vModel:=func(p jx.M,b preparedAutopilotMedia)(Analysis,error){
  vModels++
  if len(b.frames)!=2 || !bytes.Equal(b.files[0].video,videoBytes) {t.Fatal("video evidence differs")}
  return jx.M{"advertising":false,"relevance":95,"topic_match":true,"model":"test","description":"Полезный ролик","why_relevant":"Соответствует запросу","tags":[]any{},"format":"video"},nil
 }
 for i:=0;i<3;i++ {if err=a.autopilotAssessDirectComplexWith(ctx,job,vCandidates,vPrepare,vModel);err!=nil {t.Fatal(err)}}
 if vModels!=1 || vPrepares!=2 {t.Fatalf("video prepares=%d models=%d",vPrepares,vModels)}
 if err=d.Pool.QueryRow(ctx,`SELECT post,analysis FROM source_autopilot_direct_results WHERE topic_key=$1 AND source_id=$2 AND post_hash=$3`,key,source,repeatDigest(CandidatePostKey(video))).Scan(&raw,&proof);err!=nil {t.Fatal(err)}
 saved=jx.Unmarshal(raw)
 if !autopilotDirectPostProof(source,saved,jx.Unmarshal(proof),time.Now().Unix()) {t.Fatal("video proof invalid")}
 if a.MediaExisting(jx.Str(saved,"video_local"))=="" || a.MediaExisting(jx.Str(saved,"image_local"))=="" {t.Fatal("video or poster missing")}
 // Exercise the same source-policy snapshot used by interactive inventory search.
 inventoryUser:=a.User(ctx,owner,nil)
 searchVideo:=func(blocked []string,allowed func(string)bool) []publicInventoryCandidate {
  sources:=inventoryUser.directInventorySearchSources(ctx,blocked,allowed)
  return inventoryUser.searchDirectPublicMedia(ctx,"спектрофотометрия",sources,allowed)
 }
 found:=searchVideo([]string{},func(id string)bool{return id==source})
 if len(found)!=1 || CandidatePostKey(found[0].post)!=CandidatePostKey(video) {t.Fatalf("neutral video search=%v",found)}
 if found=searchVideo([]string{source},func(id string)bool{return true});len(found)!=0 {t.Fatal("blocked source searchable")}
 if found=searchVideo([]string{},func(id string)bool{return false});len(found)!=0 {t.Fatal("disallowed source searchable")}

 if err=a.deliverAutopilotDirectTopicContent(ctx,job);err!=nil {t.Fatal(err)}
 if err=d.Pool.QueryRow(ctx,`SELECT count(*) FROM pool_items WHERE user_id=$1 AND data->>'video_local'=$2`,owner,jx.Str(saved,"video_local")).Scan(&count);err!=nil || count!=1 {t.Fatalf("video delivery: %d %v",count,err)}
 if _,err=d.Pool.Exec(ctx,`UPDATE public_posts SET data=data||'{"media_incomplete":true}'::jsonb WHERE source_key=$1 AND post_key=$2`,source,CandidatePostKey(video));err!=nil {t.Fatal(err)}
 if found=searchVideo([]string{},func(id string)bool{return id==source});len(found)!=0 {t.Fatal("edited video still searchable")}

 // Mixed albums need a complete joint assessment, but must never publish
 // the partial video-only observation as a description of the entire album.
 mixed:=jx.M{"source_url":"https://t.me/direct_complex_digest","url":"https://t.me/direct_complex_digest/3","posted_at":time.Now().Unix(),"text":"Смешанный альбом с фото и видео.","image":"https://example.org/mixed.png","gallery":[]jx.M{{"image":"https://example.org/mixed.png"},{"image":"https://example.org/cover.png","video":"https://example.org/mixed.mp4"}}}
 defer d.Pool.Exec(ctx,`DELETE FROM public_posts WHERE source_key=$1 AND post_key=$2`,source,CandidatePostKey(mixed))
 members,ok:=autopilotDirectComplexMembers(source,mixed,time.Now().Unix())
 if !ok || len(members)!=2 {t.Fatalf("mixed album members=%v",members)}
 complete,err:=prepareAutopilotMedia(ctx,mixed,members,func(member jx.M)([]byte,error){return first,nil},func(url,caption string)([]byte,[][]byte,string,error){
  return videoBytes,[][]byte{second.Bytes()},"Редкая метка: гидродинамика.",nil
 })
 if err!=nil || !preparedAutopilotMediaValid(members,complete) {t.Fatalf("mixed album preparation=%v",err)}
 verdict:=jx.M{"advertising":false,"relevance":95,"topic_match":true,"model":"test","description":"Полезный смешанный альбом","why_relevant":"Соответствует запросу","tags":[]any{},"format":"photo"}
 broken:=complete
 broken.frames=[][]byte{second.Bytes(),first}
 if saved,err:=a.saveAutopilotDirectComplexResult(ctx,job,source,mixed,verdict,broken);err!=nil || saved {t.Fatalf("mismatched frames accepted: %v %v",saved,err)}
 if saved,err:=a.saveAutopilotDirectComplexResult(ctx,job,source,mixed,verdict,complete);err!=nil || !saved {t.Fatalf("mixed album save: %v %v",saved,err)}
 if err=d.Pool.QueryRow(ctx,`SELECT post,analysis FROM source_autopilot_direct_results WHERE topic_key=$1 AND source_id=$2 AND post_hash=$3`,key,source,repeatDigest(CandidatePostKey(mixed))).Scan(&raw,&proof);err!=nil {t.Fatal(err)}
 saved=jx.Unmarshal(raw)
 if !autopilotDirectPostProof(source,saved,jx.Unmarshal(proof),time.Now().Unix()) {t.Fatal("mixed album proof invalid")}
 if err=d.Pool.QueryRow(ctx,`SELECT count(*) FROM public_post_media_observations WHERE source_key=$1 AND post_key=$2`,source,CandidatePostKey(mixed)).Scan(&count);err!=nil || count!=0 {t.Fatalf("partial neutral observation published: %d %v",count,err)}
}

