package posta

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"
	"time"

	"posta/internal/jx"
)

func TestAutopilotBlueskyTextSearchRejectsUnverifiedIdentityAndMedia(t *testing.T) {
	at := time.Now()
	did := "did:plc:abcdefghijklmnopqrstuvwx"
	other := "did:plc:zyxwvutsrqponmlkjihgfedc"
	row := func(key string) jx.M {
		return jx.M{"uri": "at://" + did + "/app.bsky.feed.post/" + key,
			"author": jx.M{"did": did, "displayName": "Astronomy notes"},
			"record": jx.M{"$type": "app.bsky.feed.post", "text": "A detailed explanation of the telescope alignment procedure.", "createdAt": at.Format(time.RFC3339Nano)}}
	}
	good := row("abc123")
	forged := row("forged")
	forged["uri"] = "at://" + other + "/app.bsky.feed.post/forged"
	media := row("media")
	media["embed"] = jx.M{"$type": "app.bsky.embed.images#view"}
	labeled := row("labeled")
	labeled["labels"] = []jx.M{{"val": "sexual"}}
	old := row("old")
	jx.Map(old, "record")["createdAt"] = at.Add(-72 * time.Hour).Format(time.RFC3339Nano)
	body, err := json.Marshal(jx.M{"posts": []jx.M{good, forged, media, labeled, old, good}})
	if err != nil {
		t.Fatal(err)
	}
	got, err := autopilotBlueskyTextPosts(body, at.Unix())
	if err != nil || len(got) != 1 {
		t.Fatalf("safe public posts: %+v %v", got, err)
	}
	source := "rss:https://bsky.app/profile/" + did + "/rss"
	if !autopilotPostMatchesSource(source, got[0]) {
		t.Fatal("valid post lost source attribution")
	}
	got[0]["url"] = "https://bsky.app/profile/" + other + "/post/abc123"
	if autopilotPostMatchesSource(source, got[0]) {
		t.Fatal("same host but different author accepted")
	}
	if _, err := autopilotBlueskyTextPosts([]byte(`{"error":"unknown"}`), at.Unix()); err == nil {
		t.Fatal("invalid API response accepted")
	}
}

func TestAutopilotBlueskyAuthorFallbackRequiresOwnOriginalPosts(t *testing.T) {
	at := time.Now()
	did := "did:plc:abcdefghijklmnopqrstuvwx"
	other := "did:plc:zyxwvutsrqponmlkjihgfedc"
	record := func(owner,key string) jx.M {
		return jx.M{"uri":"at://"+owner+"/app.bsky.feed.post/"+key,"author":jx.M{"did":owner},"record":jx.M{"$type":"app.bsky.feed.post","text":"Detailed telescope alignment procedure for astronomers.","createdAt":at.Format(time.RFC3339Nano)}}
	}
	feed := jx.M{"feed":[]jx.M{
		{"post":record(did,"own")},
		{"post":record(other,"foreign")},
		{"post":record(did,"repost"),"reason":jx.M{"$type":"app.bsky.feed.defs#reasonRepost"}},
		{"post":record(did,"reply"),"reply":jx.M{}},
	}}
	calls:=0
	got,err:=autopilotBlueskyAuthorFallback("astronomy",at.Unix(),func(raw string)([]byte,error){
		calls++
		p,err:=url.Parse(raw)
		if err!=nil || p.Host!="public.api.bsky.app" {
			t.Fatalf("unexpected endpoint %q",raw)
		}
		if strings.HasSuffix(p.Path,"searchActors") {
			return json.Marshal(jx.M{"actors":[]jx.M{{"did":did},{"did":did}}})
		}
		if p.Query().Get("actor")!=did || p.Query().Get("filter")!="posts_no_replies" {
			t.Fatalf("unexpected author query %s",raw)
		}
		return json.Marshal(feed)
	})
	if err!=nil || calls!=2 || len(got)!=1 || !strings.HasSuffix(jx.Str(got[0],"url"),"/own") || !jx.Bool(got[0],"text_post") {
		t.Fatalf("calls=%d posts=%+v err=%v",calls,got,err)
	}
}

func TestAutopilotBlueskyFallbackExpandsOnlyWhenFirstAuthorsEmpty(t *testing.T) {
	at := time.Now()
	actors := []jx.M{}
	for _, suffix := range []string{"a", "b", "c", "d", "e", "f", "g"} {
		actors = append(actors, jx.M{"did": "did:plc:"+strings.Repeat("a", 23)+suffix, "displayName":"Astronomy"})
	}
	calls := 0
	fetch := func(raw string) ([]byte,error) {
		calls++
		p, _ := url.Parse(raw)
		if strings.HasSuffix(p.Path, "searchActors") {
			return json.Marshal(jx.M{"actors":actors})
		}
		did := p.Query().Get("actor")
		if calls <= 4 {
			return []byte(`{"feed":[]}`),nil
		}
		return json.Marshal(jx.M{"feed":[]jx.M{{"post":jx.M{
			"uri":"at://"+did+"/app.bsky.feed.post/own",
			"author":jx.M{"did":did},
			"record":jx.M{"$type":"app.bsky.feed.post","text":"A detailed original telescope calibration tutorial.","createdAt":at.Format(time.RFC3339Nano)},
		}}}})
	}
	got, err := autopilotBlueskyAuthorFallback("astronomy",at.Unix(),fetch)
	if err != nil || calls != 7 || len(got) != 3 {
		t.Fatalf("calls=%d posts=%d err=%v",calls,len(got),err)
	}
	calls = 0
	_, err = autopilotBlueskyAuthorFallback("astronomy",at.Unix(),func(raw string)([]byte,error){
		calls++
		if strings.Contains(raw,"searchActors") {
			return json.Marshal(jx.M{"actors":actors})
		}
		return nil,errAutopilotBlueskyFeedRateLimited
	})
	if err != errAutopilotBlueskyFeedRateLimited || calls != 2 {
		t.Fatalf("rate limit must stop author fallback: calls=%d err=%v",calls,err)
	}
}

func TestAutopilotBlueskyFallbackDoesNotMaskPartialFailureAsEmpty(t *testing.T) {
	at := time.Now()
	actors := []jx.M{
		{"did": "did:plc:abcdefghijklmnopqrstuvwx"},
		{"did": "did:plc:zyxwvutsrqponmlkjihgfedc"},
	}
	calls := 0
	posts, err := autopilotBlueskyAuthorFallback("astronomy", at.Unix(), func(raw string) ([]byte, error) {
		calls++
		if strings.Contains(raw, "searchActors") {
			return json.Marshal(jx.M{"actors": actors})
		}
		if calls == 2 {
			return []byte(`{"feed":[]}`), nil
		}
		return nil, errAutopilotBlueskyFeedRateLimited
	})
	if err != errAutopilotBlueskyFeedRateLimited || len(posts) != 0 || calls != 3 {
		t.Fatalf("partial failure masked: posts=%d calls=%d err=%v", len(posts), calls, err)
	}
}


func TestAutopilotBlueskySingleImageMatchesOriginalBlob(t *testing.T) {
	at:=time.Now()
	did:="did:plc:abcdefghijklmnopqrstuvwx"
	cid:="b"+strings.Repeat("a",58)
	full:="https://cdn.bsky.app/img/feed_fullsize/plain/"+did+"/"+cid+"@jpeg"
	row:=func(key,raw string)jx.M {
		return jx.M{"uri":"at://"+did+"/app.bsky.feed.post/"+key,"author":jx.M{"did":did},"record":jx.M{
			"$type":"app.bsky.feed.post","text":"","createdAt":at.Format(time.RFC3339Nano),
			"embed":jx.M{"$type":"app.bsky.embed.images","images":[]jx.M{{"image":jx.M{"$type":"blob","ref":jx.M{"$link":cid},"mimeType":"image/jpeg"}}}},
		},"embed":jx.M{"$type":"app.bsky.embed.images#view","images":[]jx.M{{"fullsize":raw}}}}
	}
	good:=row("good",full)
	thumb:=row("thumb",strings.Replace(full,"feed_fullsize","feed_thumbnail",1))
	foreign:=row("foreign",strings.Replace(full,did,"did:plc:zyxwvutsrqponmlkjihgfedc",1))
	wrong:=row("wrong",strings.Replace(full,cid,"b"+strings.Repeat("c",58),1))
	private:=row("private",full+"?token=secret")
	multiple:=row("multiple",full)
	jx.Map(multiple,"embed")["images"]=[]jx.M{{"fullsize":full},{"fullsize":full}}
	quoted:=row("quoted",full)
	jx.Map(quoted,"record")["embed"]=jx.M{"$type":"app.bsky.embed.record"}
	body,err:=json.Marshal(jx.M{"posts":[]jx.M{good,thumb,foreign,wrong,private,multiple,quoted}})
	if err!=nil {t.Fatal(err)}
	got,err:=autopilotBlueskyDirectPosts(body,at.Unix(),true)
	if err!=nil || len(got)!=1 || ContentImageKey(got[0])!=full || !strings.HasSuffix(jx.Str(got[0],"url"),"/good") {t.Fatalf("posts=%v err=%v",got,err)}
	if text,err:=autopilotBlueskyTextPosts(body,at.Unix());err!=nil || len(text)!=0 {t.Fatalf("text-only parser accepted images: %v %v",text,err)}
}

func TestAutopilotBlueskyAlbumRequiresAllOriginalBlobsInOrder(t *testing.T) {
 at:=time.Now()
 did:="did:plc:abcdefghijklmnopqrstuvwx"
 cid1,cid2:="b"+strings.Repeat("a",58),"b"+strings.Repeat("c",58)
 full1,full2:="https://cdn.bsky.app/img/feed_fullsize/plain/"+did+"/"+cid1+"@jpeg","https://cdn.bsky.app/img/feed_fullsize/plain/"+did+"/"+cid2+"@png"
 row:=func(key, first, second string)jx.M {
  return jx.M{"uri":"at://"+did+"/app.bsky.feed.post/"+key,"author":jx.M{"did":did},"record":jx.M{
   "$type":"app.bsky.feed.post","text":"Two related images","createdAt":at.Format(time.RFC3339Nano),
   "embed":jx.M{"$type":"app.bsky.embed.images","images":[]jx.M{
    {"image":jx.M{"$type":"blob","ref":jx.M{"$link":cid1},"mimeType":"image/jpeg"}},
    {"image":jx.M{"$type":"blob","ref":jx.M{"$link":cid2},"mimeType":"image/png"}},
   }},
  },"embed":jx.M{"$type":"app.bsky.embed.images#view","images":[]jx.M{{"fullsize":first},{"fullsize":second}}}}
 }
 body,err:=json.Marshal(jx.M{"posts":[]jx.M{row("good",full1,full2),row("swapped",full2,full1),row("partial",full1,""),row("duplicate",full1,full1)}})
 if err!=nil {t.Fatal(err)}
 posts,err:=autopilotBlueskyDirectPosts(body,at.Unix(),true)
 if err!=nil || len(posts)!=1 {t.Fatalf("posts=%v err=%v",posts,err)}
 members,ok:=autopilotDirectComplexMembers("rss:https://bsky.app/profile/"+did+"/rss",posts[0],at.Unix())
 if !ok || len(members)!=2 || jx.Str(members[0],"image")!=full1 || jx.Str(members[1],"image")!=full2 {t.Fatalf("album=%v",members)}
}

func TestAutopilotBlueskyFallbackRotatesPastInactiveAuthors(t *testing.T) {
	at := time.Now()
	var actors []jx.M
	for _, suffix := range []string{"a", "b", "c", "d", "e", "f", "g", "h"} {
		actors = append(actors, jx.M{"did": "did:plc:" + strings.Repeat("a", 23) + suffix, "displayName": "Astronomy"})
	}
	var visited []string
	fetch := func(raw string) ([]byte, error) {
		p, _ := url.Parse(raw)
		if strings.HasSuffix(p.Path, "searchActors") {
			return json.Marshal(jx.M{"actors": actors})
		}
		did := p.Query().Get("actor")
		visited = append(visited, did)
		if did != jx.Str(actors[6], "did") {
			return []byte(`{"feed":[]}`), nil
		}
		return json.Marshal(jx.M{"feed": []jx.M{{"post": jx.M{
			"uri": "at://" + did + "/app.bsky.feed.post/own",
			"author": jx.M{"did": did},
			"record": jx.M{"$type": "app.bsky.feed.post", "text": "A detailed original telescope calibration tutorial.", "createdAt": at.Format(time.RFC3339Nano)},
		}}}})
	}
	posts, err := autopilotBlueskyAuthorFallbackAt("astronomy", at.Unix(), 0, fetch)
	if err != nil || len(posts) != 0 || len(visited) != 6 {
		t.Fatalf("first pass exceeded bounded window: posts=%d visited=%v err=%v", len(posts), visited, err)
	}
	visited = nil
	posts, err = autopilotBlueskyAuthorFallbackAt("astronomy", at.Unix(), 1, fetch)
	if err != nil || len(posts) != 1 || len(visited) != 6 || visited[0] != jx.Str(actors[6], "did") {
		t.Fatalf("later active author starved: posts=%d visited=%v err=%v", len(posts), visited, err)
	}
}

func TestAutopilotBlueskyAuthorWindowsCoverDirectoryAndShift(t *testing.T) {
	for _, tc := range []struct {
		count int
		turn int64
		want int
	}{
		{0, 0, 0}, {1, 100, 0}, {12, 0, 0}, {12, 1, 6}, {12, 2, 1}, {12, 3, 7},
		{8, 1, 6}, {8, 2, 1}, {5, 1, 1}, {12, -1, 0},
	} {
		if got := autopilotBlueskyAuthorOffset(tc.count, tc.turn); got != tc.want {
			t.Errorf("count=%d turn=%d offset=%d want=%d", tc.count, tc.turn, got, tc.want)
		}
	}
}
