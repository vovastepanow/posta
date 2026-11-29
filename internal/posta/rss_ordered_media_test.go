package posta

import (
	"testing"
	"strings"

	"posta/internal/jx"
)

func TestRSSOrderedMixedMedia(t *testing.T) {
	raw := []byte(`<rss xmlns:media="http://search.yahoo.com/mrss/"><channel><item><guid>mixed</guid><title>Example</title><media:content url="https://example.org/a.jpg" type="image/jpeg"/><enclosure url="https://example.org/a.mp4" type="video/mp4"/><media:thumbnail url="https://example.org/cover.jpg"/><media:content url="https://example.org/b.webm" type="video/webm"/><enclosure url="https://example.org/a.jpg" type="image/jpeg"/></item></channel></rss>`)
	posts,err:=RSSParse(raw,10,"","https://example.org/feed",false,false,0)
	if err!=nil||len(posts)!=1{t.Fatal(posts,err)}
	m:=jx.Maps(posts[0],"gallery")
	if len(m)!=3||jx.Str(m[0],"image")!="https://example.org/a.jpg"||jx.Str(m[1],"video")!="https://example.org/a.mp4"||jx.Str(m[1],"image")!="https://example.org/cover.jpg"||jx.Str(m[2],"video")!="https://example.org/b.webm"{t.Fatalf("media lost: %v",m)}
}
func TestRSSAnonymousTextRecordsDoNotCollide(t *testing.T){
	raw:=[]byte(`<rss><channel><item><title>First text</title></item><item><title>Second text</title></item></channel></rss>`)
	posts,err:=RSSParse(raw,10,"","https://example.org/feed",true,true,0)
	if err!=nil||len(posts)!=2||jx.Str(posts[0],"post_id")==jx.Str(posts[1],"post_id"){t.Fatalf("identity collision: %v %v",posts,err)}
}
func TestRSSUnsupportedVideoNotComplete(t *testing.T){
	raw:=[]byte(`<rss><channel><item><guid>clip</guid><title>Video</title><enclosure url="https://example.org/v.mov" type="video/quicktime"/><enclosure url="https://example.org/c.jpg" type="image/jpeg"/></item></channel></rss>`)
	posts,err:=RSSParse(raw,1,"","https://example.org/feed",true,true,0)
	if err!=nil||len(posts)!=1||!jx.Bool(posts[0],"media_incomplete"){t.Fatalf("incomplete video accepted: %v %v",posts,err)}
	if _,_,ok:=publicClassificationInput(posts[0]);ok{t.Fatal("incomplete post classified")}
}
func TestRSSRejectsCredentialMediaURL(t *testing.T){
	if raw:=rssHTTPS("https://user:pass@example.org/a.jpg","");raw!=""{t.Fatal(strings.Split(raw,"@")[1])}
}

func TestRSSAudioAttachmentsAreNotTextOrCoverOnly(t *testing.T) {
	for _, tc := range []struct {
		name, attachment, want string
	}{
		{"enclosure", `<enclosure url="https://example.org/talk.mp3" type="audio/mpeg"/>`, "https://example.org/talk.mp3"},
		{"untyped", `<enclosure url="https://example.org/talk.m4a"/>`, "https://example.org/talk.m4a"},
		{"inline with explicit cover", `<enclosure url="https://example.org/cover.jpg" type="image/jpeg"/><description><![CDATA[<audio><source src="/talk.ogg" type="audio/ogg"></audio>]]></description>`, "https://example.org/talk.ogg"},
		{"unknown URL", `<enclosure type="audio/mpeg"/>`, ""},
		{"unknown inline URL", `<description><![CDATA[<audio controls></audio>]]></description>`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := []byte(`<rss><channel><item><guid>audio</guid><title>Meaningful caption</title>`+tc.attachment+`</item></channel></rss>`)
			posts, err := RSSParse(raw, 1, "", "https://example.org/feed", false, true, 0)
			if err != nil || len(posts) != 1 {
				t.Fatalf("audio observation lost: %v %v", posts, err)
			}
			p := posts[0]
			urls := jx.Strs(p, "audios")
			if !jx.Bool(p,"media_incomplete") || !jx.Bool(p,"audio_declared") || jx.Bool(p,"text_post") || jx.Bool(p,"article_source") || postMediaInventoryComplete(p) {
				t.Fatalf("audio misclassified as complete: %v", p)
			}
			if tc.want == "" && len(urls) != 0 || tc.want != "" && (len(urls) != 1 || urls[0] != tc.want) {
				t.Fatalf("audio inventory %v, want %q", urls, tc.want)
			}
		})
	}
}

func TestRSSMissingDeclaredPhotoOrVideoCannotBecomeText(t *testing.T) {
	for _, attachment := range []string{
		`<enclosure type="image/jpeg"/>`,
		`<enclosure type="video/mp4"/>`,
		`<media:group><media:content type="image/jpeg"/></media:group>`,
		`<enclosure url="https://example.org/a.svg" type="image/svg+xml"/>`,
		`<enclosure url="https://example.org/cover.jpg" type="image/jpeg"/><description><![CDATA[<video></video>]]></description>`,
	} {
		raw := []byte(`<rss xmlns:media="http://search.yahoo.com/mrss/"><channel><item><guid>missing</guid><title>Meaningful caption</title>`+attachment+`</item></channel></rss>`)
		posts, err := RSSParse(raw, 1, "", "https://example.org/feed", false, true, 0)
		if err != nil || len(posts) != 1 || !jx.Bool(posts[0],"media_incomplete") || jx.Bool(posts[0],"text_post") || postMediaInventoryComplete(posts[0]) {
			t.Fatalf("declared media lost: %s: %v %v",attachment,posts,err)
		}
	}
}

func TestRSSUnsupportedEnclosureRemainsUnknown(t *testing.T) {
	raw := []byte(`<rss><channel><item><guid>doc</guid><title>Meaningful caption</title><enclosure url="https://example.org/a.pdf" type="application/pdf"/></item></channel></rss>`)
	posts, err := RSSParse(raw, 1, "", "https://example.org/feed", false, true, 0)
	if err != nil || len(posts)!=1 || postMediaInventoryComplete(posts[0]) || jx.Bool(posts[0],"text_post") {
		t.Fatalf("document was mistaken for a text-only post: %v %v",posts,err)
	}
}

func TestRSSGenericBinaryVideoIsNotLost(t *testing.T) {
	raw := []byte(`<rss><channel><item><guid>video</guid><title>Meaningful caption</title><enclosure url="https://example.org/a.mp4" type="application/octet-stream"/></item></channel></rss>`)
	posts, err := RSSParse(raw, 1, "", "https://example.org/feed", false, true, 0)
	if err != nil || len(posts)!=1 || jx.Str(posts[0],"video")!="https://example.org/a.mp4" || jx.Bool(posts[0],"media_incomplete") {
		t.Fatalf("generic video lost: %v %v",posts,err)
	}
}
