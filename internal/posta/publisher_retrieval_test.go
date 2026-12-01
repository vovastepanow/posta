package posta

import (
	"context"
	"fmt"
	"posta/internal/jx"
	"strings"
	"testing"
	"time"
)

func TestPublisherEvidenceNeedsRecurrence(t *testing.T) {
	item := publisherCorpusItem{Candidate: DiscoveryCandidate{Platform: PlatformTelegram, ID: "example", Info: jx.M{}}, Documents: []string{"a", "b", "c", "d"}, URLs: []string{"u0", "u1", "u2", "u3"}, Posts: []jx.M{{"url": "u0", "posted_at": now()}}}
	run := func(matches []any) publisherCorpusItem {
		t.Helper()
		out, err := publisherApplyMatches([]publisherCorpusItem{item}, []int{0}, []jx.M{{"id": float64(0), "matching_posts": matches, "direct_matching_posts": matches, "uncertain": false}})
		if err != nil {
			t.Fatal(err)
		}
		return out[0]
	}
	incidental := run([]any{float64(2)})
	if incidental.Status != "incidental_match" || len(publisherCandidateResults([]publisherCorpusItem{incidental}, nil, 4)) != 0 {
		t.Fatal("one post nominated entire publisher")
	}
	regular := run([]any{0, 1, 2})
	if regular.Score != .75 || len(publisherCandidateResults([]publisherCorpusItem{regular}, nil, 4)) != 1 {
		t.Fatal("valid repeated matches lost")
	}
	if got := jx.ToStrs(regular.Candidate.Info["publisher_matching_urls"]); len(got) != 3 || got[2] != "u2" {
		t.Fatal(got)
	}
}

func TestPublisherRejectsMalformedEvidence(t *testing.T) {
	item := publisherCorpusItem{Documents: []string{"a", "b", "c"}}
	for _, r := range []jx.M{
		{"matching_posts": []any{0}, "uncertain": false},
		{"id": 0, "matching_posts": []any{3}, "uncertain": false},
		{"id": 0, "matching_posts": []any{.5}, "uncertain": false},
		{"id": 0, "matching_posts": []any{"1"}, "uncertain": false},
		{"id": 0, "matching_posts": []any{1, 1}, "uncertain": false},
		{"id": 0, "matching_posts": []any{1}},
		{"id": 0, "matching_posts": []any{1}, "uncertain": "false"},
	} {
		if _, err := publisherApplyMatches([]publisherCorpusItem{item}, []int{0}, []jx.M{r}); err == nil {
			t.Fatalf("accepted malformed result: %#v", r)
		}
	}
	if _, err := publisherApplyMatches([]publisherCorpusItem{item}, []int{0}, nil); err == nil {
		t.Fatal("accepted incomplete response")
	}
}

func TestPublisherDocumentsUseRecentIndependentPublications(t *testing.T) {
	at := time.Now().Unix()
	posts := []jx.M{
		{"text": "Подробный рецепт домашнего овощного супа", "url": "u1", "posted_at": at - 100},
		{"text": "Подробный рецепт домашнего овощного супа", "url": "copy", "posted_at": at - 200},
		{"text": "Рецепт пирога с яблоками и корицей", "url": "u2", "posted_at": at - 86400},
		{"text": "Как приготовить вкусный домашний омлет", "url": "u3", "posted_at": at - 40*86400},
		{"text": "Обрезанный пост с неизвестным продолжением", "url": "partial", "posted_at": at, "text_incomplete": true},
	}
	docs, urls, sampled := publisherRetrievalDocuments(posts, at)
	if len(docs) != 3 || len(urls) != 3 || urls[2] != "u3" || sampled != 5 {
		t.Fatalf("lost chronology/dedup/partial guard: %v %v", docs, urls)
	}
	for _, p := range posts {
		p["posted_at"] = at - 400*86400
	}
	if docs, _, _ = publisherRetrievalDocuments(posts, at); len(docs) != 0 {
		t.Fatal("inactive feed admitted")
	}
}

func TestPublisherSelectionKeepsIncidentalPostWithoutPromotingAuthor(t *testing.T) {
	item := publisherCorpusItem{Candidate: DiscoveryCandidate{Platform: PlatformTelegram, ID: "mixed", Info: jx.M{"publisher_direct_matching_urls": []string{"https://t.me/mixed/2"}}}, Status: "incidental_match", Score: .25, Documents: []string{"a", "b", "c", "d"}, Posts: []jx.M{
		{"url": "https://t.me/mixed/1", "text": "Не связанная с запросом новость"},
		{"url": "https://t.me/mixed/2", "text": "Подходящая публикация", "image": "https://example.org/photo.jpg", "retrieval_description": "neutral observation"},
	}}
	result := publisherSearchSelection([]publisherCorpusItem{item}, nil)
	posts := result.Posts[PlatformTelegram]
	if len(result.Sources) != 0 || len(posts) != 1 || jx.Str(posts[0], "image") == "" || jx.Has(posts[0], "retrieval_description") {
		t.Fatalf("incidental selection corrupted: %#v", result)
	}
	item.Status = "uncertain"
	if result = publisherSearchSelection([]publisherCorpusItem{item}, nil); len(result.Posts) != 0 {
		t.Fatal("unknown model result staged")
	}
}

func TestPublisherWeakSimilarityCannotNominateSource(t *testing.T) {
	// On the real meme cohort, generic beauty posts have weak similarities
	// to many queries. Repetition alone must not nominate that publisher.
	item := publisherCorpusItem{Candidate: DiscoveryCandidate{Platform: PlatformTelegram, ID: "generic_beauty", Info: jx.M{"publisher_query_anchor": false, "publisher_matching_urls": []string{"u1", "u2", "u3", "u4"}, "publisher_direct_matching_urls": []string{}}}, Documents: []string{"a", "b", "c", "d", "e"}, Score: .8, Status: "ranked", Posts: []jx.M{{"url": "u1", "text": "generic beauty post"}}}
	result := publisherSearchSelection([]publisherCorpusItem{item}, nil)
	if len(result.Sources) != 0 || len(result.Posts) != 0 {
		t.Fatal("weak corpus similarity escaped into expensive assessment")
	}
	item.Candidate.Info["publisher_query_anchor"] = true
	item.Candidate.Info["publisher_direct_matching_urls"] = []string{"u1"}
	result = publisherSearchSelection([]publisherCorpusItem{item}, nil)
	if len(result.Sources) != 0 || len(result.Posts[PlatformTelegram]) != 1 {
		t.Fatal("strong query evidence lost")
	}
}

func TestPublisherDescriptionIsNotRepeatedPublicationEvidence(t *testing.T) {
	at := time.Now().Unix()
	footer := "Добро пожаловать на наш канал! Здесь мемы, психология, рецепты и вирусные ролики каждый день."
	posts := []jx.M{}
	for i, title := range []string{"Прохождение компьютерной игры про монстров", "Гоночный заезд на новой трассе", "Игровой стрим с прохождением миссии"} {
		posts = append(posts, jx.M{"text": title + "\n\n" + footer, "url": title, "posted_at": at - int64(i+1)})
	}
	docs, _, _ := publisherRetrievalDocuments(posts, at)
	if len(docs) != 3 {
		t.Fatal(docs)
	}
	for _, doc := range docs {
		if strings.Contains(doc, "психология") || strings.Contains(doc, "рецепты") {
			t.Fatalf("publisher promotion counted as publication content: %s", doc)
		}
	}
}

func TestPublisherHashtagsAreNotPublicationEvidence(t *testing.T) {
	at := time.Now().Unix()
	posts := []jx.M{
		{"text": "Прохождение компьютерной игры про монстров\n\n#психология #рецепты #мемы #продвижение", "url": "u1", "posted_at": at - 1},
		{"text": "Гоночный заезд на новой трассе\n\n#психология #рецепты #мемы #подписка", "url": "u2", "posted_at": at - 2},
		{"text": "Игровой стрим с прохождением миссии\n\n#психология #рецепты #мемы #просмотры", "url": "u3", "posted_at": at - 3},
	}
	docs, _, _ := publisherRetrievalDocuments(posts, at)
	if len(docs) != 3 {
		t.Fatal(docs)
	}
	for _, doc := range docs {
		if strings.Contains(doc, "психология") || strings.Contains(doc, "рецепты") {
			t.Fatalf("hashtags became source evidence: %s", doc)
		}
	}
}

func TestPublisherIntentKeepsOriginalTopic(t *testing.T) {
	intent := publisherRetrievalIntent("Лайфстайл", "распаковка")
	if !strings.Contains(intent, "Лайфстайл") || !strings.Contains(intent, "повседневная рутина") || !strings.Contains(intent, "распаковка") {
		t.Fatal("technical word replaced user intent", intent)
	}
	intent = publisherRetrievalIntent("обзоры камер для ночной съёмки", "камера")
	if !strings.Contains(intent, "ночной съёмки") {
		t.Fatal("lost free-query constraint", intent)
	}
}

func TestPublisherIntentFailureCannotUseLocalSimilarityAsApproval(t *testing.T) {
	a := &App{publisherEncoder: &publisherLocalEncoder{}}
	items := []publisherCorpusItem{{Documents: []string{"post a", "post b", "post c"}, Score: 1, Status: "recalled"}}
	if result, err := a.rerankPublisherCorpus(context.Background(), "Лайфстайл", "распаковка", items); err == nil || len(result) != 0 {
		t.Fatal("missing intent model permitted source assessment", result, err)
	}
	if len(publisherCandidateResults(items, nil, 4)) != 0 {
		t.Fatal("dense recall admitted a publisher")
	}
}

func TestPublisherEvidenceCountsWholeRecentWindow(t *testing.T) {
	at := now()
	var posts []jx.M
	for i := 0; i < 8; i++ {
		p := jx.M{"url": fmt.Sprintf("https://t.me/window/%d", i+1), "posted_at": at - int64(i)}
		if i < 3 {
			p["text"] = fmt.Sprintf("Распаковываю посылку номер %d и показываю содержимое", i)
		}
		posts = append(posts, p)
	}
	docs, urls, sampled := publisherRetrievalDocuments(posts, at)
	item := publisherCorpusItem{Candidate: DiscoveryCandidate{Platform: PlatformTelegram, ID: "window"}, Posts: posts, Documents: docs, URLs: urls, Sampled: sampled}
	matches := []any{0, 1, 2}
	ranked, err := publisherApplyMatches([]publisherCorpusItem{item}, []int{0}, []jx.M{{"id": 0, "matching_posts": matches, "direct_matching_posts": matches, "uncertain": false}})
	if err != nil {
		t.Fatal(err)
	}
	found := publisherSearchSelection(ranked, nil)
	if ranked[0].Score != 3.0/8 || len(found.Sources) != 0 || len(found.Posts[PlatformTelegram]) != 3 {
		t.Fatalf("unreadable posts inflated recurrence: %#v", found)
	}
}

func TestPublisherOriginalSearchHitsCannotEstablishRecurrence(t *testing.T) {
	at := now()
	posts := []jx.M{}
	for i := 1; i <= 5; i++ {
		posts = append(posts, jx.M{"source_url": "https://t.me/publicreview", "url": fmt.Sprintf("https://t.me/publicreview/%d", i), "posted_at": at, "text": fmt.Sprintf("Подробная публикация о содержимом новой посылки номер %d", i)})
	}
	items := publisherSearchHits(map[string][]jx.M{PlatformTelegram: posts}, map[string]bool{"https://t.me/publicreview/2": true}, at)
	if len(items) != 4 {
		t.Fatal(len(items))
	}
	var ranked []publisherCorpusItem
	for _, item := range items {
		rows, err := publisherApplyMatches([]publisherCorpusItem{item}, []int{0}, []jx.M{{"id": 0, "matching_posts": []any{0}, "direct_matching_posts": []any{0}, "uncertain": false}})
		if err != nil {
			t.Fatal(err)
		}
		ranked = append(ranked, rows...)
	}
	found := publisherSearchSelection(ranked, nil)
	if len(found.Sources) != 0 || len(found.Posts[PlatformTelegram]) != 4 {
		t.Fatal(found)
	}
}

func TestPublisherPublicIntentUsesOnlyPublishedQueries(t *testing.T) {
	if !publisherPublicIntent("Лайфстайл", "распаковка") || !publisherPublicIntent("мемы", "мемы") || publisherPublicIntent("мемы", "внутренний проект") || publisherPublicIntent("личная тема", "мемы") || publisherPublicIntent("Еда и кулинария", "мемы") {
		t.Fatal("wrong public query scope")
	}
}

func TestPublisherBotTeasersNeedIndependentContent(t *testing.T) {
	at := now()
	posts := []jx.M{
		{"url": "u1", "text": "Осилишь все мемы?: @examplebot", "posted_at": at},
		{"url": "u2", "text": "Ты не готов: @examplebot", "posted_at": at - 1},
		{"url": "u3", "text": "100к мемов: https://t.me/examplebot?start=memes", "posted_at": at - 2},
		{"url": "u4", "text": "Очень много мемов: @examplebot", "posted_at": at - 3, "retrieval_description": "На рисунке кот отвечает на вопрос хозяина шуткой о дедлайнах."},
	}
	docs, urls, sampled := publisherRetrievalDocuments(posts, at)
	if sampled != 4 || len(docs) != 1 || urls[0] != "u4" || strings.Contains(docs[0], "examplebot") {
		t.Fatalf("%v %v %d", docs, urls, sampled)
	}
}

func TestPublisherDirectQuoteMustBelongToThatPost(t *testing.T) {
	docs := []string{"Распаковка новых покупок из магазина", "Вечерний рум-тур по квартире"}
	row := jx.M{"matching_posts": []any{0, 1}, "direct_evidence": []any{
		jx.M{"post": 0, "quote": "Распаковка новых покупок"},
		jx.M{"post": 1, "quote": "распаковка новых покупок"},
		jx.M{"post": 1, "quote": "по"},
	}}
	got := publisherGroundedMatches(docs, row)
	if len(got) != 1 || got[0] != 0 {
		t.Fatalf("unsubstantiated direct matches: %v", got)
	}
}
