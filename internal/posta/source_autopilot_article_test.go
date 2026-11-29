package posta

import (
	"strings"
	"testing"

	"posta/internal/jx"
)

func TestAutopilotRSSBodyCanUseTextAdmissionWithoutCover(t *testing.T) {
	body := strings.Repeat("An article explains a practical social media reporting method. ", 30)
	raw := `<rss xmlns:content="http://purl.org/rss/1.0/modules/content/"><channel><item><title>Title</title><link>https://example.com/story</link><content:encoded><![CDATA[<p>` + body + `</p><img src="https://example.com/cover.jpg">]]></content:encoded></item></channel></rss>`
	posts, err := RSSParse([]byte(raw), 1, "", "https://example.com/feed", true, true, 0)
	if err != nil || len(posts) != 1 {
		t.Fatalf("parse: %v %+v", err, posts)
	}
	post := posts[0]
	if !jx.Bool(post, "rss_article_body") || ContentImageKey(post) == "" {
		t.Fatalf("missing body provenance or cover: %+v", post)
	}
	alternative := autopilotTextArticleAlternative("rss:https://example.com/feed", post, true)
	if alternative == nil || PostItemHasMedia(alternative) || !jx.Bool(alternative, "text_post") ||
		CandidatePostKey(alternative) != CandidatePostKey(post) || CandidateTextKey(alternative) == "" ||
		AnalysisText(alternative) != AnalysisText(post) || ContentImageKey(post) == "" {
		t.Fatalf("text alternative changed identity, leaked cover, or mutated input: %+v", alternative)
	}
	for _, tc := range []struct {
		source string
		post   jx.M
		allow  bool
	}{
		{"rss:https://example.com/feed", post, false},
		{"rss:https://wrong.example/feed", post, true},
		{"telegram:example", post, true},
		{"rss:https://example.com/feed", jx.Merge(post, jx.M{"rss_article_body": false}), true},
		{"rss:https://example.com/feed", jx.Merge(post, jx.M{"video": "https://example.com/video.mp4"}), true},
		{"rss:https://example.com/feed", jx.Merge(post, jx.M{"source_sensitive": true}), true},
	} {
		if got := autopilotTextArticleAlternative(tc.source, tc.post, tc.allow); got != nil {
			t.Fatalf("unsafe alternative: %+v", got)
		}
	}
}

func TestRSSArticleBodyUsesFullContentInsteadOfSummary(t *testing.T) {
	full := strings.Repeat("Full editorial body with concrete examples and original evidence. ", 25) + "FINAL PARAGRAPH"
	summary := "A short preview, not the publication body."
	for _, tc := range []struct {
		name, xml string
	}{
		{"RSS", `<rss><channel><item><title>Article</title><link>https://example.com/story</link><description>` + summary + `</description><content><![CDATA[<p>` + full + `</p>]]></content></item></channel></rss>`},
		{"Atom", `<feed xmlns="http://www.w3.org/2005/Atom"><entry><title>Article</title><link href="https://example.com/story"/><summary>` + summary + `</summary><content type="html"><![CDATA[<p>` + full + `</p>]]></content></entry></feed>`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			posts, err := RSSParse([]byte(tc.xml), 1, "", "https://example.com/feed", true, true, 0)
			if err != nil || len(posts) != 1 || !jx.Bool(posts[0], "rss_article_body") ||
				!strings.Contains(AnalysisText(posts[0]), "FINAL PARAGRAPH") || strings.Contains(AnalysisText(posts[0]), summary) {
				t.Fatalf("full body not selected: %v %v", posts, err)
			}
		})
	}
	raw := `<rss><channel><item><title>Article</title><link>https://example.com/story</link><description>` + full + `</description><content>Short body</content></item></channel></rss>`
	posts, err := RSSParse([]byte(raw), 1, "", "https://example.com/feed", true, true, 0)
	if err != nil || len(posts) != 1 || jx.Bool(posts[0], "rss_article_body") {
		t.Fatalf("non-substantive body marked complete: %v %v", posts, err)
	}
}
