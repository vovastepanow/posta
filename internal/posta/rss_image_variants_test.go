package posta

import (
	"strings"
	"testing"

	"posta/internal/jx"
)

func TestGuardianRenditionsPreserveDistinctMedia(t *testing.T) {
	const prefix="https://i.guim.co.uk/img/media/abcd/0_0_4000_2400/master/4000.jpg?auto=format&amp;fit=max&amp;quality=85&amp;s=0123456789abcdef0123456789abcdef&amp;width="
	raw:=`<rss xmlns:media="http://search.yahoo.com/mrss/"><channel><item><title>Article</title><link>https://www.theguardian.com/news/article</link><media:content type="image/jpeg" url="`+prefix+`140"/><media:content type="image/jpeg" url="`+prefix+`460"/><media:content type="image/jpeg" url="`+prefix+`1000"/><media:content type="image/jpeg" url="https://example.org/another.jpg"/></item></channel></rss>`
	posts,err:=RSSParse([]byte(raw),1,"","https://www.theguardian.com/news/rss",true,true,0)
	if err!=nil || len(posts)!=1 {t.Fatal(posts,err)}
	album,ok:=completePostAlbum(posts[0])
	if !ok || len(album)!=2 || !strings.HasSuffix(jx.Str(album[0],"image"),"width=1000") ||
		jx.Str(album[1],"image")!="https://example.org/another.jpg" {t.Fatalf("incorrect inventory: %v",album)}
}

func TestGuardianRenditionsCannotAuthorizeArbitraryMediaQueries(t *testing.T) {
	const good="https://i.guim.co.uk/img/media/abcd/0_0_4000_2400/master/4000.jpg?auto=format&fit=max&quality=85&s=0123456789abcdef0123456789abcdef&width=1000"
	if !autopilotPublicPostURL(good,true) {t.Fatal("public rendition rejected")}
	for _,bad:=range []string{
		good+"&token=secret",good+"&width=120",strings.Replace(good,"i.guim.co.uk","i.guim.co.uk.evil.org",1),
		strings.Replace(good,"i.guim.co.uk","user@i.guim.co.uk",1),strings.Replace(good,"/img/media/","/private/",1),
		strings.Replace(good,".jpg",".mp4",1),strings.Replace(good,"width=1000","width=100000",1),
		strings.Replace(good,"fit=max","fit=crop",1),strings.Replace(good,"s=0123456789abcdef0123456789abcdef","s=private",1),
	} {
		if autopilotPublicPostURL(bad,true) {t.Fatal("unverified rendition accepted")}
	}
	f:=[]rssFile{{URL:good,Type:"image/jpeg"},{URL:strings.Replace(good,"width=1000","width=140",1),Type:"image/jpeg"}}
	if len(rssGuardianRenditions(f,"https://other.example/feed"))!=2 {t.Fatal("unrelated feed lost attachments")}
}
