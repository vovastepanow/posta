package posta

import (
	"os"
	"strings"
	"testing"

	"posta/internal/jx"
)

// Поиск по запросу: отбор по словам, дубли, один пост с источника, издание новости, разбор vc.ru.

func noSkip(jx.M) bool { return false }

func TestQueryPlanFallback(t *testing.T) {
	p := queryPlanFallback("Тюмень")
	if len(p.RU) != 1 || p.RU[0] != "Тюмень" {
		t.Fatalf("ru: %v", p.RU)
	}
	if len(p.Hashtags) != 1 || p.Hashtags[0] != "#Тюмень" {
		t.Fatalf("hashtags: %v", p.Hashtags)
	}
	if len(p.Must) != 1 || p.Must[0] != "тюмень" {
		t.Fatalf("must: %v", p.Must)
	}
}

func TestOsnovaPostContainsFullArticle(t *testing.T) {
	body := strings.Repeat("Текст статьи. ", 500) + "Конец статьи"
	d := jx.M{"url": "https://vc.ru/test/123456-example", "title": "Заголовок", "blocks": []jx.M{
		{"type": "text", "data": jx.M{"text": "<p>" + body + "</p>"}},
	}}
	p := osnovaSearchPost(d, "vc.ru", "")
	if p == nil || !strings.Contains(jx.Str(p, "text"), "Конец статьи") || !strings.Contains(jx.Str(p, "text"), "Заголовок") {
		t.Fatal("текст поста должен содержать заголовок и статью целиком")
	}
}

func TestQueryLex(t *testing.T) {
	plan := QueryPlan{RU: []string{"шрек фильм"}, Must: []string{"шрек"}}
	cases := []struct {
		text string
		want float64
	}{
		{"Шрек вернулся в кино", 1},
		{"Новый фильм про осла", 0},
		{"Про шреков и болото", 1},
	}
	for _, c := range cases {
		if got := queryLex(jx.M{"text": c.text}, plan); got != c.want {
			t.Errorf("%q: want %v, got %v", c.text, c.want, got)
		}
	}
	// часть обязательных слов даёт 0.6, целая формулировка без must тоже
	both := QueryPlan{Must: []string{"тюмень", "экспедиция"}}
	if got := queryLex(jx.M{"text": "Тюмень сегодня"}, both); got != 0.6 {
		t.Errorf("часть must: want 0.6, got %v", got)
	}
	if got := queryLex(jx.M{"text": "Тюменский мороз"}, QueryPlan{Must: []string{"тюмень"}}); got != 1 {
		t.Errorf("основа слова: want 1, got %v", got)
	}
}

func TestRankQuerySearchOnePerSourceAndDedupe(t *testing.T) {
	now64 := now()
	plan := QueryPlan{Must: []string{"тюмень"}}
	mk := func(src, text, img string, age int64) jx.M {
		return jx.M{"source_key": src, "text": text, "image": img, "posted_at": now64 - age, "url": src + text}
	}
	by := map[string][]jx.M{
		PlatformTelegram: {
			mk("telegram:a", "Тюмень утром", "1.jpg", 300),
			mk("telegram:a", "Тюмень вечером", "2.jpg", 100),
			mk("telegram:a", "Ничего про город", "3.jpg", 50), // не про запрос — отсев
		},
		PlatformRSS: {
			mk("rss:b", "Тюмень новости", "4.jpg", 200),
			mk("rss:c", "Тюмень утром", "1.jpg", 900), // та же картинка, что у telegram:a — оставляем раньше опубликованный
			mk("rss:d", "Реклама: тюмень бесплатно подписывайтесь", "5.jpg", 10),
		},
	}
	out := rankQuerySearch(by, plan, 30, noSkip)
	srcs := map[string]int{}
	total := 0
	for _, posts := range out {
		for _, p := range posts {
			srcs[ContentSourceKey(p)]++
			total++
		}
	}
	for src, n := range srcs {
		if n > 1 {
			t.Errorf("источник %s: %d постов, want 1", src, n)
		}
	}
	if srcs["telegram:a"] != 1 || srcs["rss:b"] != 1 {
		t.Errorf("источники: %v", srcs)
	}
	// дубль картинки: остаётся более ранняя публикация (rss:c), а не «Тюмень утром» из telegram:a
	if srcs["rss:c"] != 1 {
		t.Errorf("дубль картинки: должна остаться ранняя публикация rss:c: %v", srcs)
	}
	for _, posts := range out {
		for _, p := range posts {
			if jx.Str(p, "url") == "telegram:aТюмень утром" {
				t.Errorf("дубль картинки из telegram:a не должен попасть в очередь")
			}
		}
	}
	if srcs["rss:d"] != 0 {
		t.Errorf("реклама должна отсеяться: %v", srcs)
	}
	if total != 3 {
		t.Errorf("всего постов: want 3 (по одному с telegram:a, rss:b, rss:c), got %d", total)
	}
}

func TestRankQuerySearchPlatformCap(t *testing.T) {
	plan := QueryPlan{Must: []string{"шрек"}}
	var posts []jx.M
	for i := 0; i < 80; i++ {
		src := "rss:s" + string(rune('a'+i%26)) + string(rune('a'+i/26))
		posts = append(posts, jx.M{"source_key": src, "text": "шрек", "image": "i" + src, "posted_at": now() - 60, "url": src})
	}
	out := rankQuerySearch(map[string][]jx.M{PlatformRSS: posts}, plan, 30, noSkip)
	if n := len(out[PlatformRSS]); n != int(querySearchPlatformCap*querySearchQueueMax) {
		t.Errorf("доля одной площадки: want %d, got %d", int(querySearchPlatformCap*querySearchQueueMax), n)
	}
}

func TestGoogleNewsPublishers(t *testing.T) {
	data, err := os.ReadFile("../../tools/fixtures/gnews_rss.xml")
	if err != nil {
		t.Skip("нет фикстуры:", err)
	}
	m := googleNewsPublishers(rssLoad(data))
	if len(m) == 0 {
		t.Fatal("издания не найдены")
	}
	for link, host := range m {
		if host == "" || host == "news.google.com" {
			t.Errorf("ссылка %s: издание %q — нужен домен издания, не Google", link, host)
		}
	}
}

func TestOsnovaSearchPost(t *testing.T) {
	raw, err := os.ReadFile("../../tools/fixtures/vc_search.json")
	if err != nil {
		t.Skip("нет фикстуры:", err)
	}
	items := jx.Maps(jx.Map(jx.Unmarshal(raw), "result"), "items")
	if len(items) == 0 {
		t.Fatal("в фикстуре нет записей")
	}
	p := osnovaSearchPost(jx.Map(items[0], "data"), "vc.ru", "тюмень")
	if p == nil {
		t.Fatal("запись не разобрана")
	}
	if jx.Str(p, "url") == "" || jx.Str(p, "text") == "" || jx.Str(p, "source_key") != "rss:vc.ru" {
		t.Errorf("поля: url=%q source_key=%q text=%q", jx.Str(p, "url"), jx.Str(p, "source_key"), jx.Str(p, "text"))
	}
	author := PostSearchAuthor(p)
	if author == nil {
		t.Fatal("real article lost its publisher")
	}
	source, ok := autopilotCandidateID(*author)
	if !ok || !autopilotPostMatchesSource(source, p) {
		t.Fatalf("real API article did not match publisher: %q", source)
	}
}

func TestQueryScoreCacheDependsOnExactEvidenceAndRoute(t *testing.T) {
	base := queryScoreCacheKey("match", "owner", "prompt", "model", "title", "body")
	for _, key := range []string{
		queryScoreCacheKey("match", "other", "prompt", "model", "title", "body"),
		queryScoreCacheKey("match", "owner", "changed prompt", "model", "title", "body"),
		queryScoreCacheKey("match", "owner", "prompt", "other model", "title", "body"),
		queryScoreCacheKey("match", "owner", "prompt", "model", "changed title", "body"),
		queryScoreCacheKey("match", "owner", "prompt", "model", "title", "changed body"),
		queryScoreCacheKey("plan", "owner", "prompt", "model", "title", "body"),
	} {
		if key == base {
			t.Fatal("query cache reused a different context or evidence")
		}
	}
}

func TestQueryRerankProtectedContentIsNotSentToOptionalCloudModel(t *testing.T) {
	for _, item := range []jx.M{
		{"source_key": "own:123", "text": "private text"},
		{"source_key": "source:123", "text": "owner source"},
		{"source_key": "rss:public", "source_sensitive": true},
		{"nsfw": true},
		{"fetched_via": "telegram_mtproto"},
		{"attachment_recovered": true},
		{"safety": []string{"adult"}},
	} {
		if !queryRerankProtected(item) {
			t.Errorf("protected input classified as public: %v", item)
		}
	}
	if queryRerankProtected(jx.M{"source_key": "rss:public", "text": "ordinary news"}) {
		t.Fatal("ordinary public result lost optional reranking")
	}
}

func TestQueryRerankHintIsBoundedAndNotPersisted(t *testing.T) {
	item := jx.M{"text": "SMM case"}
	high := withQueryRerankHint(item, "SMM", 100)
	low := withQueryRerankHint(item, "SMM", 0)
	if queryRerankMultiplier(high, "smm") != 1.25 || queryRerankMultiplier(low, "smm") != 0.75 || queryRerankMultiplier(item, "smm") != 1 {
		t.Fatal("query hint must be bounded and neutral without evidence")
	}
	if queryRerankMultiplier(high, "other") != 1 || queryRerankMultiplier(high, "") != 1 || item["_query_rank_score"] != nil {
		t.Fatal("query hint leaked to a different request or mutated input")
	}
	high["_query_rank_score"] = 101
	if queryRerankMultiplier(high, "smm") != 1 {
		t.Fatal("invalid score influenced ranking")
	}
	record := analysisRecord(jx.M{}, low, "SMM", "text")
	if record["_query_rank_for"] != nil || record["_query_rank_score"] != nil {
		t.Fatal("transient search score was persisted in the record")
	}
}

func TestInventoryRankIsTransientAndQueryScoped(t *testing.T) {
	item := jx.M{"text": "Продвижение соцсетей"}
	ranked := withInventoryRank(item, "SMM", 1)
	if !inventoryPriority(ranked, "smm") || inventoryPriority(ranked, "other") || inventoryPriority(item, "smm") {
		t.Fatal("index rank leaked outside its query")
	}
	if inventoryPriority(withInventoryRank(item, "SMM", 61), "smm") || inventoryRank(withInventoryRank(item, "SMM", 241), "smm") != 0 {
		t.Fatal("unbounded rank")
	}
	record := analysisRecord(jx.M{}, ranked, "SMM", "text")
	if record["_inventory_rank"] != nil || record["_inventory_rank_for"] != nil {
		t.Fatal("retrieval rank persisted in editorial record")
	}
}

func TestPrimaryIntentRetainsInventoryRank(t *testing.T) {
	query := collectorRetrievalQuery("C++", "", true)
	post := withInventoryRank(jx.M{"url":"https://example.org/a","text":"Templates"}, query, 1)
	if !inventoryPriority(post, "C++") || inventoryPriority(post, "C#") || inventoryPriority(post, "C") {
		t.Fatal("index rank lost primary intent or crossed literal queries")
	}
	ranked := withQueryRerankHint(post, "C++", 90)
	if queryRerankHint(ranked,"C#") != 50 {
		t.Fatal("reranker reused a different intent")
	}
	if collectorRetrievalQuery("C++", "templates", true) != "C++ ? templates" ||
		collectorRetrievalQuery("C++ ? templates", "templates", true) != "C++ ? templates" ||
		collectorRetrievalQuery("C++", "templates", false) != "templates" ||
		collectorRetrievalQuery("C++", "", false) != "" {
		t.Fatal("retrieval lost or duplicated the full request")
	}
	refined := withInventoryRank(post, "C++ ? templates", 1)
	if !inventoryPriority(refined, collectorRetrievalQuery("C++", "templates", true)) ||
		inventoryPriority(refined, collectorRetrievalQuery("C#", "templates", true)) ||
		inventoryPriority(refined, "templates") {
		t.Fatal("refinement rank leaked across independent intents")
	}
}

func TestMergePublicPostsPreservesRankOnlyForSameEvidence(t *testing.T) {
	fresh := jx.M{"url":"https://example.org/a","text":"Templates","views":200}
	stored := withInventoryRank(jx.M{"url":"https://example.org/a","text":"Templates","views":1},"C++",1)
	got := mergePublicPosts([]jx.M{fresh},[]jx.M{stored})
	if len(got)!=1 || !inventoryPriority(got[0],"C++") || jx.Int(got[0],"views")!=200 || fresh["_inventory_rank"]!=nil {
		t.Fatalf("rank or fresh data lost: %v",got)
	}
	changed := jx.Copy(fresh)
	changed["text"]="Other content"
	got=mergePublicPosts([]jx.M{changed},[]jx.M{stored})
	if len(got)!=1 || inventoryPriority(got[0],"C++") {
		t.Fatal("rank of previous evidence reused")
	}
}

func TestOpenNativeSearchKeepsBoundedUnmatchedCandidates(t *testing.T) {
	var posts []jx.M
	for i := 0; i < 30; i++ {
		posts = append(posts, jx.M{"source_key": "src:" + string(rune('A'+i)),
			"url": "https://example.org/" + string(rune('A'+i)), "text": "synonym " + string(rune('A'+i)), "posted_at": now()})
	}
	plan := QueryPlan{Must: []string{"keyword"}}
	got := rankQuerySearch(map[string][]jx.M{PlatformRSS: posts}, plan, 30, noSkip, true)[PlatformRSS]
	if len(got) != 20 {
		t.Fatalf("unmatched native candidates must reach review within a bounded budget: %d", len(got))
	}
	if got := queryPlanIncludeOriginal("C#", QueryPlan{RU: []string{"C++", "C"}}); len(got.RU) != 3 || got.RU[0] != "C#" {
		t.Fatalf("query plan collapsed different punctuation: %v", got.RU)
	}
}

func TestOpenQueryPlanAndTelegramRecallDoNotRequireExcludedWords(t *testing.T) {
	query := "C++ ? без рекламы"
	plan := queryPlanFallbackForMode(query, true)
	if len(plan.Must) != 0 || len(plan.RU) != 2 || plan.RU[0] != query || plan.RU[1] != "C++" {
		t.Fatalf("fallback lost the original subject or added a false requirement: %+v", plan)
	}
	compound := "C++ + Rust ? без рекламы"
	compoundPlan := queryPlanFallbackForMode(compound, true)
	wantTerms := []string{compound, "C++ + Rust", "C++", "Rust"}
	if len(compoundPlan.Must) != 0 || !jx.Equal(compoundPlan.RU, wantTerms) {
		t.Fatalf("compound fallback broke punctuation or emitted an exclusion: %+v", compoundPlan)
	}
	literal := "Как продавать без рекламы"
	if p := queryPlanFallbackForMode(literal, true); !jx.Equal(p.RU, []string{literal}) {
		t.Fatalf("fallback guessed a new subject from free-form wording: %+v", p)
	}
	post := jx.M{"text": "Шаблоны и указатели", "url": "https://t.me/example/1", "posted_at": now()}
	if !queryTelegramCandidate(post, []string{"реклама"}, true) {
		t.Fatal("open Telegram search discarded a candidate before review")
	}
	if queryTelegramCandidate(post, []string{"реклама"}, false) {
		t.Fatal("historical comparison gate changed")
	}
	ranked := rankQuerySearch(map[string][]jx.M{PlatformTelegram: {post}}, plan, 30, noSkip, true)
	if len(ranked[PlatformTelegram]) != 1 {
		t.Fatal("bounded native ranker lost candidate without literal words")
	}
}

func TestRankQuerySearchKeepsDistinctArticlesWithSharedCover(t *testing.T) {
	cover := "https://example.org/shared-cover.jpg"
	a := jx.M{"url": "https://example.org/article/a", "source_key": "rss:example.org", "article_source": true, "image": cover, "text": "Робототехника: новые датчики", "posted_at": now() - 60}
	b := jx.M{"url": "https://example.org/article/b", "source_key": "rss:example.org", "article_source": true, "image": cover, "text": "Робототехника: управление приводами", "posted_at": now() - 120}
	duplicate := jx.Copy(a)
	duplicate["url"] = "https://example.org/article/a?utm_source=feed"
	duplicate["posted_at"] = now() - 180
	if queryDedupKey(a) == queryDedupKey(b) || queryDedupKey(a) != queryDedupKey(duplicate) {
		t.Fatal("article identity must distinguish content but ignore tracking parameters")
	}
	got := rankQuerySearch(map[string][]jx.M{PlatformRSS: {a, b, duplicate}}, QueryPlan{Must: []string{"робототехника"}}, 30, noSkip, true)[PlatformRSS]
	if len(got) != 2 {
		t.Fatalf("want two distinct articles, got %d", len(got))
	}
}

func TestOpenQueryRerankDoesNotSpendCaptionCallsOrBuryMedia(t *testing.T) {
	media := []jx.M{
		{"image": "https://example.org/a.jpg"},
		{"video": "https://example.org/b.mp4"},
		{"media_incomplete": true},
	}
	for _, item := range media {
		if !queryRerankMediaProtected(item, "camera", true) {
			t.Fatalf("media sent to caption-only reranker: %v", item)
		}
		if queryRerankMediaProtected(item, "camera", false) {
			t.Fatalf("legacy unindexed behavior changed: %v", item)
		}
	}
	if queryRerankMediaProtected(jx.M{"text": "camera review"}, "camera", true) {
		t.Fatal("text-only candidate was protected")
	}
	if !queryRerankMediaProtected(withInventoryRank(media[0], "camera", 1), "camera", false) {
		t.Fatal("legacy indexed media protection lost")
	}
	got := queryRerankRestoreSlots([]jx.M{{"text": "better"}, {"text": "worse"}}, media[:2], []int{0, 2})
	if len(got) != 4 || jx.Str(got[0], "image") == "" || jx.Str(got[1], "text") != "better" ||
		jx.Str(got[2], "video") == "" || jx.Str(got[3], "text") != "worse" {
		t.Fatalf("protected positions changed: %v", got)
	}
}
