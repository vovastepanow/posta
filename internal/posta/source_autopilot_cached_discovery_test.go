package posta

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"posta/internal/db"
	"posta/internal/jx"
)

func TestCachedListingCandidatesRequireExactPublicIdentity(t *testing.T) {
	at := time.Now()
	const id = "cached_channel"
	date := at.UTC().Format(time.RFC3339)
	page := fmt.Sprintf(`<div class="tgme_widget_message" data-post="%s/123"><div class="tgme_widget_message_text">Публичный материал для проверки.</div><time datetime="%s"></time></div>`, id, date)
	res := FetchResultURL{URL:"https://t.me/s/"+id, FetchResult:FetchResult{OK:true,Status:200,Bytes:[]byte(page)}}
	got := autopilotCachedListingCandidates(PlatformTelegram,id,"telegram:"+id,res,at.Unix())
	if len(got)!=1 || !autopilotPostMatchesSource("telegram:"+id,got[0]) {
		t.Fatalf("cached public post not found: %v",got)
	}
	if got=autopilotCachedListingCandidates(PlatformTelegram,id,"telegram:other_channel",res,at.Unix());len(got)!=0 {
		t.Fatal("foreign publisher accepted")
	}
	res.Status=206
	if got=autopilotCachedListingCandidates(PlatformTelegram,id,"telegram:"+id,res,at.Unix());len(got)!=0 {
		t.Fatal("partial listing accepted")
	}
	res.Status=200
	res.URL="https://evil.example/s/"+id
	if got=autopilotCachedListingCandidates(PlatformTelegram,id,"telegram:"+id,res,at.Unix());len(got)!=0 {
		t.Fatal("foreign origin accepted")
	}
}

func TestAutopilotCachedDiscoveryPostgres(t *testing.T) {
	dsn:=os.Getenv("POSTA_AUTOPILOT_TEST_DSN")
	if dsn=="" {t.Skip("requires isolated database")}
	ctx:=context.Background()
	d,err:=db.Open(ctx,dsn)
	if err!=nil {t.Fatal(err)}
	defer d.Close()
	if _,err=d.Migrate(ctx);err!=nil {t.Fatal(err)}
	a:=&App{DB:d,autopilotListings:NewMemCache(8)}
	if err=a.LoadCatalog(ctx);err!=nil {t.Fatal(err)}
	topic:="cached discovery "+randHex(6)
	key:=autopilotTopicKey(topic)
	job:=&autopilotJob{Scope:autopilotAutoScope,Kind:autopilotAutoKind,Topic:topic,TopicKey:key}
	at:=time.Now()
	date:=at.UTC().Format(time.RFC3339)
	for i, id := range []string{"cached_good_channel","cached_excluded_channel","cached_old_channel","cached_other_topic"} {
		source:="telegram:"+id
		k:=key
		if i==3 {k=autopilotTopicKey(topic+" other")}
		defer d.Pool.Exec(ctx,`DELETE FROM source_autopilot_collection_passes WHERE scope='public' AND topic_key=$1 AND source_id=$2`,k,source)
		defer d.Pool.Exec(ctx,`DELETE FROM source_autopilot_sources WHERE scope='public' AND topic_key=$1 AND source_id=$2`,k,source)
		if _,err=d.Pool.Exec(ctx,`INSERT INTO source_autopilot_sources(scope,topic_key,source_id,state,policy_version,first_seen_at)
			VALUES('public',$1,$2,'rejected',$3,$4)`,k,source,TopicProfileVersion,at.Unix());err!=nil {t.Fatal(err)}
		fetched:=at.Unix()
		if i==2 {fetched=at.Add(-time.Hour).Unix()}
		if _,err=d.Pool.Exec(ctx,`INSERT INTO source_autopilot_collection_passes(scope,topic_key,source_id,slot,fetched_at,fetched_count)
			VALUES('public',$1,$2,1,$3,1)`,k,source,fetched);err!=nil {t.Fatal(err)}
		page:=fmt.Sprintf(`<div class="tgme_widget_message" data-post="%s/123"><div class="tgme_widget_message_text">Публичный материал для проверки.</div><time datetime="%s"></time></div>`,id,date)
		a.rememberAutopilotListing(source,FetchResultURL{URL:"https://t.me/s/"+id,FetchResult:FetchResult{OK:true,Status:200,Bytes:[]byte(page)}},1)
	}
	defer d.Pool.Exec(ctx,`DELETE FROM source_autopilot_overrides WHERE scope='public' AND topic_key=$1`,key)
	if _,err=d.Pool.Exec(ctx,`INSERT INTO source_autopilot_overrides(scope,topic_key,source_id,owner_id,decision,updated_at)
		VALUES('public',$1,'telegram:cached_excluded_channel','','excluded',extract(epoch from now())::bigint)`,key);err!=nil {t.Fatal(err)}
	got,err:=a.autopilotCachedDiscoveryPosts(ctx,job)
	if err!=nil || len(got[PlatformTelegram])!=1 || !autopilotPostMatchesSource("telegram:cached_good_channel",got[PlatformTelegram][0]) {t.Fatalf("cached discovery=%v %v",got,err)}
	var count int
	if err=d.Pool.QueryRow(ctx,`SELECT count(*) FROM source_autopilot_collection_passes WHERE scope='public' AND topic_key=$1`,key).Scan(&count);err!=nil || count!=3 {t.Fatalf("cache fabricated a fetch: %d %v",count,err)}
	var state string
	if err=d.Pool.QueryRow(ctx,`SELECT state FROM source_autopilot_sources WHERE scope='public' AND topic_key=$1 AND source_id='telegram:cached_good_channel'`,key).Scan(&state);err!=nil || state!="rejected" {t.Fatalf("cached discovery promoted source: %s %v",state,err)}
	if jx.Str(got[PlatformTelegram][0],"url")!="https://t.me/cached_good_channel/123" {t.Fatalf("unexpected post URL: %v",got)}
}

func TestCachedOKListingPreservesGroupIdentity(t *testing.T) {
	at := time.Now()
	const id = "1234567890123"
	page := `<li class="item it feed-card" data-json="topicId&quot;:&quot;123"><div class="topic-text_content">Оригинальный публичный материал для редакционной проверки.<div class="widget-list"><span class="tstmp feed_descr">вчера 12:00</span></li>`
	res := FetchResultURL{URL: okGroupURL(id), FetchResult: FetchResult{OK: true, Status: 200, Bytes: []byte(page)}}
	posts := autopilotCachedListingCandidates(PlatformOK, id, "ok:"+id, res, at.Unix())
	if len(posts) != 1 {
		t.Fatalf("OK post not assessable: %v", posts)
	}
	for _, link := range []string{
		"https://ok.ru/group/9876543210123/topic/123",
		"https://ok.ru/group/" + id + "/topic/0",
		"https://other.ok.ru/group/" + id + "/topic/123",
		"https://ok.ru/group/" + id,
	} {
		post := jx.Copy(posts[0])
		post["url"] = link
		if autopilotPostMatchesSource("ok:"+id, post) {
			t.Fatalf("unverified group post accepted: %s", link)
		}
	}
}

func TestCachedEditorialRSSRetainsVerifiedListingIdentity(t *testing.T) {
	const feed = "https://example.org/news.xml"
	at := time.Now()
	body := fmt.Sprintf(`<rss><channel><item><title>Editorial article</title><link>https://example.org/posts/123</link><pubDate>%s</pubDate><description>Concrete original reporting with meaningful details.</description></item><item><title>External item</title><link>https://other.example/posts/456</link><pubDate>%s</pubDate><description>External syndicated story.</description></item></channel></rss>`, at.Format(time.RFC1123Z), at.Format(time.RFC1123Z))
	res := FetchResultURL{URL: feed, FetchResult: FetchResult{OK: true, Status: 200, Bytes: []byte(body)}}
	posts := autopilotCachedListingCandidates(PlatformRSS, feed, "rss:"+feed, res, at.Unix())
	if len(posts) != 1 || jx.Str(posts[0], "public_rss_listing") != feed || !autopilotPostMatchesSource("rss:"+feed, posts[0]) {
		t.Fatalf("verified editorial listing lost or external item admitted: %v", posts)
	}
	if autopilotPostMatchesSource("rss:https://example.org/other.xml", posts[0]) {
		t.Fatal("same-domain different feed accepted")
	}
	raw, err := RSSParse([]byte(body), 20, "", feed, true, true, 0)
	if err != nil || len(raw) != 2 || jx.Str(raw[0], "public_rss_listing") != "" || PostSearchAuthor(raw[0]) != nil {
		t.Fatalf("unverified raw parser gained provenance: %v %v", raw, err)
	}
}
