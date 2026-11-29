package posta

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"sort"
	"os"
	"strings"
	"testing"
	"time"

	"posta/internal/jx"
)

// This is an intake cohort, not a relevance benchmark. Publishers are fixed
// before fetching and no model verdict, keyword filter or source approval is
// used to select the records. The artifact contains no raw media or text.
type openAuditSource struct {
	Platform, ID, Cohort string
}

var openAuditSources = []openAuditSource{
	{PlatformRSS, "https://feeds.bbci.co.uk/news/technology/rss.xml", "technology"},
	{PlatformRSS, "https://feeds.bbci.co.uk/news/science_and_environment/rss.xml", "science"},
	{PlatformRSS, "https://feeds.bbci.co.uk/news/business/rss.xml", "business"},
	{PlatformRSS, "https://feeds.bbci.co.uk/news/health/rss.xml", "health"},
	{PlatformRSS, "https://feeds.bbci.co.uk/news/entertainment_and_arts/rss.xml", "culture"},
	{PlatformRSS, "https://feeds.bbci.co.uk/sport/rss.xml", "sport"},
	{PlatformRSS, "https://feeds.bbci.co.uk/news/world/rss.xml", "news"},
	{PlatformRSS, "https://hnrss.org/frontpage", "technology"},
	{PlatformRSS, "https://hnrss.org/show", "technology"},
	{PlatformRSS, "https://hnrss.org/ask", "discussion"},
	{PlatformRSS, "https://github.com/yt-dlp/yt-dlp/releases.atom", "software"},
	{PlatformRSS, "https://github.com/golang/go/releases.atom", "software"},
	{PlatformRSS, "https://daringfireball.net/feeds/json", "technology"},
	{PlatformRSS, "https://www.manton.org/feed.json", "blogging"},
	{PlatformRSS, "https://habr.com/ru/rss/all/all/", "technology"},
	{PlatformRSS, "https://habr.com/ru/rss/hubs/programming/articles/all/", "software"},
	{PlatformRSS, "https://habr.com/ru/rss/hubs/marketing/articles/all/", "marketing"},
	{PlatformRSS, "https://habr.com/ru/rss/hubs/career/articles/all/", "career"},
	{PlatformRSS, "https://habr.com/ru/rss/hubs/popular_science/articles/all/", "science"},
	{PlatformRSS, "https://vc.ru/rss", "business"},
	{PlatformRSS, "https://dtf.ru/rss", "games"},
	{PlatformRSS, "https://www.nasa.gov/rss/dyn/breaking_news.rss", "space"},
	{PlatformRSS, "https://www.esa.int/rssfeed/Our_Activities/Space_Science", "space"},
	{PlatformRSS, "https://www.theguardian.com/food/rss", "food"},
	{PlatformRSS, "https://www.theguardian.com/books/rss", "books"},
	{PlatformRSS, "https://www.theguardian.com/travel/rss", "travel"},
	{PlatformRSS, "https://www.theguardian.com/artanddesign/rss", "art"},
	{PlatformRSS, "https://www.theguardian.com/football/rss", "sport"},
	{PlatformRSS, "https://www.theguardian.com/film/rss", "film"},
	{PlatformRSS, "https://www.theguardian.com/games/rss", "games"},
	{PlatformRSS, "https://lemmy.world/feeds/c/cats.xml", "pets"},
	{PlatformRSS, "https://lemmy.world/feeds/c/cooking.xml", "food"},
	{PlatformRSS, "https://lemmy.world/feeds/c/games.xml", "games"},
	{PlatformRSS, "https://lemmy.world/feeds/c/technology.xml", "technology"},
	{PlatformRSS, "https://lemmy.world/feeds/c/memes.xml", "humor"},
	{PlatformRSS, "https://pikabu.ru/community/dog_kot", "pets"},
	{PlatformRSS, "https://pikabu.ru/community/kotiki_obormotiki", "pets"},
	{PlatformRSS, "https://pikabu.ru/community/aibolit", "pets"},
	{PlatformTelegram, "cryptovalerii", "technology"},
	{PlatformTelegram, "impergroup", "business"},
	{PlatformTelegram, "budni_evangelista", "marketing"},
	{PlatformTelegram, "aakhromova", "marketing"},
	{PlatformTelegram, "pnk_rb", "finance"},
	{PlatformTelegram, "iprosviriakova", "marketing"},
	{PlatformTelegram, "alfabank_career", "career"},
	{PlatformTelegram, "aba_association", "business"},
	{PlatformTelegram, "kyuzhanina", "blogging"},
	{PlatformTelegram, "avito_career", "career"},
	{PlatformTelegram, "betterchance_ru", "career"},
	{PlatformTelegram, "bossmarketer", "marketing"},
	{PlatformTelegram, "elama_russia", "marketing"},
	{PlatformTelegram, "komreda", "blogging"},
	{PlatformTelegram, "dmitriy_verbniakov", "technology"},
	{PlatformTelegram, "agencymanagement", "business"},
	{PlatformTelegram, "devs_today", "marketing"},
	{PlatformTelegram, "memesboxess", "humor"},
	{PlatformTelegram, "inst_prikol", "humor"},
}

type openAuditSample struct {
	ID        string `json:"id"`
	URL       string `json:"url"`
	Source    string `json:"source"`
	Platform  string `json:"platform"`
	Cohort    string `json:"cohort"`
	Kind      string `json:"kind"`
	TextHash  string `json:"text_sha256"`
	TextRunes int    `json:"text_runes"`
	Published int64  `json:"published_at"`
	Fresh     bool   `json:"fresh"`
	// "candidate" is not a proof of full evidence; only a review input.
	TextCandidate bool `json:"text_candidate"`
	ArticlePreview bool `json:"article_preview"`
	HasVideo bool `json:"has_video"`
}

type openAuditSourceResult struct {
	Platform, ID, Cohort, Status string
	HTTP, Parsed, Added, Excluded, Duplicates int
	Fresh, SourceMatched, FreshSourceMatched, StageText, StageImage, StageComplex int
}

type openAuditCorpus struct {
	Schema     int                     `json:"schema"`
	AsOf       int64                   `json:"as_of"`
	Target     int                     `json:"target"`
	Sources    []openAuditSourceResult `json:"sources"`
	Samples    []openAuditSample       `json:"samples"`
	ByKind     map[string]int          `json:"by_kind"`
	ByPlatform map[string]int          `json:"by_platform"`
	ByCohort   map[string]int          `json:"by_cohort"`
}

func auditSHA256(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func openAuditMediaKind(p jx.M) string {
	if postHasStandaloneAudio(p) {
		return "audio"
	}
	album, complete := completePostAlbum(p)
	if !complete || jx.Bool(p, "text_incomplete") {
		return "incomplete"
	}
	if len(album) > 1 {
		return "album"
	}
	if PostItemHasVideo(p) {
		return "video"
	}
	if ContentImageKey(p) != "" {
		return "image"
	}
	if PostItemHasMedia(p) {
		return "incomplete"
	}
	if jx.Bool(p, "article_source") && !jx.Bool(p, "rss_article_body") {
		return "article_preview"
	}
	if AnalysisText(p) == "" {
		return "incomplete"
	}
	return "text"
}

// Distinguish original URL identity from exact text clones. Do not deduplicate
// two media items simply because they share a caption.
func openAuditAdd(c *openAuditCorpus, src openAuditSource, p jx.M, seenURL, seenText map[string]bool) string {
	raw := jx.Str(p, "url")
	if !autopilotPublicPostURL(raw, false) || sourceReviewSensitive(p) || jx.Bool(p, "attachment_recovered") {
		return "excluded"
	}
	key := CandidatePostKey(p)
	if key == "" {
		return "excluded"
	}
	body := AnalysisText(p)
	kind := openAuditMediaKind(p)
	hash := auditSHA256(body)
	textKey := auditSHA256(collapseSpaces(strings.ToLower(body)))
	dedupText := kind == "text" && runeLen(body) >= 80
	if seenURL[key] || (dedupText && seenText[textKey]) {
		return "duplicate"
	}
	seenURL[key] = true
	if dedupText {
		seenText[textKey] = true
	}
	at := jx.Int(p, "posted_at")
	c.Samples = append(c.Samples, openAuditSample{
		ID: auditSHA256(key), URL: raw, Source: src.ID, Platform: src.Platform, Cohort: src.Cohort,
		Kind: kind, TextHash: hash, TextRunes: runeLen(body), Published: at,
		Fresh: at > 0 && at <= c.AsOf+300 && c.AsOf-at <= 2*86400,
		TextCandidate: kind == "text",
		ArticlePreview: jx.Bool(p,"article_source")&&!jx.Bool(p,"rss_article_body"), HasVideo:PostItemHasVideo(p),
	})
	c.ByKind[kind]++
	c.ByPlatform[src.Platform]++
	c.ByCohort[src.Cohort]++
	return "added"
}

func TestOpenAuditCorpusDeduplicatesWithoutLosingMedia(t *testing.T) {
	c := openAuditCorpus{AsOf: now(), ByKind: map[string]int{}, ByPlatform: map[string]int{}, ByCohort: map[string]int{}}
	urls, texts := map[string]bool{}, map[string]bool{}
	src := openAuditSource{PlatformRSS, "https://example.org/feed", "science"}
	body := strings.Repeat("Long original public explanation. ", 5)
	post := jx.M{"url":"https://example.org/1", "text":body, "text_post":true, "posted_at":c.AsOf}
	if got:=openAuditAdd(&c,src,post,urls,texts);got!="added" {t.Fatal(got)}
	if got:=openAuditAdd(&c,src,jx.Merge(post,jx.M{"url":"https://example.org/2"}),urls,texts);got!="duplicate" {t.Fatal(got)}
	for _, path := range []string{"3","4"} {
		p:=jx.Merge(post,jx.M{"url":"https://example.org/"+path,"image":"https://example.org/"+path+".jpg","text_post":false})
		if got:=openAuditAdd(&c,src,p,urls,texts);got!="added" {t.Fatal(got)}
	}
	if got:=openAuditAdd(&c,src,jx.Merge(post,jx.M{"url":"https://example.org/5?token=secret"}),urls,texts);got!="excluded" {t.Fatal(got)}
	if len(c.Samples)!=3 || c.ByKind["text"]!=1 || c.ByKind["image"]!=2 {t.Fatalf("wrong counts: %+v",c)}
}

func TestOpenEditorialLiveCorpus(t *testing.T) {
	path := os.Getenv("POSTA_OPEN_AUDIT_CORPUS")
	if path == "" {
		t.Skip("explicit isolated public intake only")
	}
	ctx,cancel:=context.WithTimeout(context.Background(),7*time.Minute)
	defer cancel()
	u:=(&App{}).User(ctx,"",nil)
	c:=openAuditCorpus{Schema:1,AsOf:now(),Target:500,ByKind:map[string]int{},ByPlatform:map[string]int{},ByCohort:map[string]int{}}
	urls,texts:=map[string]bool{},map[string]bool{}
	mediaPath:=os.Getenv("POSTA_OPEN_AUDIT_MEDIA")
	var mediaCandidates []openAuditMediaCandidate
	// A fixed upper limit of 20 parsed entries per source, no pagination.
	// Keep every source's status, even if the target has already been reached.
	for _,src:=range openAuditSources {
		row:=openAuditSourceResult{Platform:src.Platform,ID:src.ID,Cohort:src.Cohort,Status:"not_attempted"}
		if ctx.Err()==nil {
			var res FetchResultURL
			if src.Platform==PlatformTelegram {
				HostThrottle("t.me",1500*time.Millisecond)
				res=autopilotReadListing("https://t.me/s/"+src.ID,BrowserUA,u.RSSGet)
			} else if pikabuCommunityURL(src.ID)!="" {
				HostThrottle("pikabu.ru",1500*time.Millisecond)
				res=autopilotReadListing(src.ID,BrowserUA,u.RSSGet)
			} else {
				res=autopilotReadRSS(src.ID,u.RSSGet)
			}
			row.HTTP=res.Status
			if !res.OK {
				row.Status=autopilotFeedReadReason(res)
			} else {
				posts,reason:=autopilotParseReviewListing(src.Platform,src.ID,src.ID,res)
				row.Parsed=len(posts)
				row.Status="ok"
				if reason!="" {row.Status=reason} else if len(posts)==0 {row.Status="empty"}
				if reason=="" {
					for _,p:=range posts[:min(20,len(posts))] {
						switch openAuditAdd(&c,src,p,urls,texts) {
						case "added":
							row.Added++
							sample:=c.Samples[len(c.Samples)-1]
							source:="rss:"+src.ID
							if src.Platform==PlatformTelegram {source="telegram:"+src.ID}
							if sample.Fresh {row.Fresh++}
							if autopilotPostMatchesSource(source,p) {row.SourceMatched++;if sample.Fresh {row.FreshSourceMatched++}}
							if len(autopilotSafePostHints(source,[]jx.M{p},c.AsOf))>0 {row.StageText++}
							if autopilotDirectImageInput(source,p,c.AsOf) {row.StageImage++}
							if autopilotDirectComplexInput(source,p,c.AsOf) {row.StageComplex++}
							if strings.Contains(src.ID,"www.theguardian.com/") && row.Added<=2 {
								t.Logf("AUDIT_CDN source=%s images=%v",src.ID,openAuditURLShapes(jx.Strs(p,"images")))
							}
							if mediaPath!="" {
								if sample.Fresh && (sample.Kind=="image" || sample.Kind=="album") && !sample.HasVideo {
									mediaCandidates=append(mediaCandidates,openAuditMediaCandidate{Sample:sample,Post:p})
								}
							}
						case "duplicate":row.Duplicates++
						default:row.Excluded++
						}
					}
				}
			}
		}
		c.Sources=append(c.Sources,row)
		t.Logf("AUDIT_SOURCE platform=%s cohort=%s id=%s status=%s HTTP=%d parsed=%d unique=%d duplicate=%d excluded=%d",row.Platform,row.Cohort,row.ID,row.Status,row.HTTP,row.Parsed,row.Added,row.Duplicates,row.Excluded)
		t.Logf("AUDIT_STAGE source=%s fresh=%d matched=%d fresh_matched=%d text=%d image=%d complex=%d",row.ID,row.Fresh,row.SourceMatched,row.FreshSourceMatched,row.StageText,row.StageImage,row.StageComplex)
	}
	out,err:=os.OpenFile(path,os.O_CREATE|os.O_EXCL|os.O_WRONLY,0600)
	if err!=nil {t.Fatal(err)}
	enc:=json.NewEncoder(out)
	enc.SetIndent("","  ")
	if err=enc.Encode(c);err!=nil {out.Close();t.Fatal(err)}
	if err=out.Close();err!=nil {t.Fatal(err)}
	t.Logf("AUDIT_CORPUS sources=%d unique=%d target=%d kinds=%v platforms=%v cohorts=%v",len(c.Sources),len(c.Samples),c.Target,c.ByKind,c.ByPlatform,c.ByCohort)
	if len(c.Samples)==0 {t.Fatal("no public candidate evidence captured")}
	// A small sample is a measurable shortfall, never an accuracy failure.
	if len(c.Samples)<c.Target {t.Logf("INTAKE_SHORTFALL missing=%d",c.Target-len(c.Samples))}
	if mediaPath!="" {runOpenAuditMediaIntake(t,mediaPath,mediaCandidates)}
}

// Only structural metadata: never print CDN query values or full media URLs.
// Keep this independent of the production CDN validator so unknown shapes remain visible.
func openAuditURLShapes(raws []string) []string {
	var out []string
	for _,raw:=range raws {
		u,err:=url.Parse(raw)
		if err!=nil {out=append(out,"invalid");continue}
		var keys []string
		for k:=range u.Query() {keys=append(keys,k)}
		sort.Strings(keys)
		out=append(out,u.Hostname()+":"+auditSHA256(u.Path)[:12]+":"+strings.Join(keys,","))
	}
	return out
}
