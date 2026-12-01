package posta

import (
	"slices"
	"testing"

	"posta/internal/jx"
)

func TestRankCollectorPostsPreservesBlindMediaAndExploration(t *testing.T) {
	items := []jx.M{{"id": "old"}, {"id": "visual"}, {"id": "weak"}, {"id": "strong"}, {"id": "best"}, {"id": "good"}}
	rankCollectorSlots(items, []int{0, 2, 3, 4, 5}, []float64{.1, .2, .9, 1, .8})
	var ids []string
	for _, item := range items {
		ids = append(ids, jx.Str(item, "id"))
	}
	if !slices.Equal(ids, []string{"best", "visual", "strong", "good", "old", "weak"}) {
		t.Fatal(ids)
	}
}

func TestCollectorExplicitAdvertiserLine(t *testing.T) {
	if !PostIsAdvertisement(jx.M{"text": "Разбор инвестиционного счёта\nРеклама. ООО Банк, ИНН 1234567890", "video": "a.mp4"}) ||
		PostIsAdvertisement(jx.M{"text": "Как правильно указать реквизиты рекламодателя? В статье разбираем ИНН и erid."}) {
		t.Fatal("advertiser disclosure must be specific")
	}
}

func TestCollectorRankIncludesEndOfLongQueue(t *testing.T) {
	slots := collectorRankSample(500, 64)
	if slots[0] != 0 || slots[31] != 31 || slots[len(slots)-1] != 499 {
		t.Fatal(slots)
	}
	for i := 1; i < len(slots); i++ {
		if slots[i] <= slots[i-1] {
			t.Fatal(slots)
		}
	}
}

func TestPreparedFormatVerdictAndLegacyIdentity(t *testing.T) {
	p := preparedTopicByTitle("Еда и кулинария")
	for _, row := range []jx.M{{}, {"prepared_format": true}, {"prepared_format": "финансовая грамотность"}} {
		if validPreparedFormatVerdict(p.Title, row) {
			t.Fatalf("invalid format accepted: %v", row)
		}
	}
	if !validPreparedFormatVerdict(p.Title, jx.M{"prepared_format": "нет"}) || p.accepts("нет") || !p.accepts("рецепт или способ приготовления") {
		t.Fatal("wrong meaning for missing, negative, or accepted format")
	}
	if !validPreparedFormatVerdict("новости о ресторанах", jx.M{}) {
		t.Fatal("prepared limits applied to a free query")
	}
	post := jx.M{"url": "https://example.org/report", "text": "Анонс открытия заведения"}
	analysis := jx.M{"description": "Новость об открытии", "evidence": "открытие", "model": "test"}
	card := analysisRecord(analysis, post, p.Title, "text")
	if preparedFormatKey(post, analysis) != preparedFormatKey(card, card) {
		t.Fatal("old result cannot be matched to its delivered copy")
	}
	if preparedFormatKey(post, analysis) == preparedFormatKey(post, jx.Merge(analysis, jx.M{"description": "Дегустация и отзыв о трёх блюдах"})) {
		t.Fatal("changed evidence reused an old format")
	}
}

func TestPublisherLimitStillOffersIndividualPostsForAssessment(t *testing.T) {
	existing := jx.M{"url": "https://example.org/a"}
	candidate := jx.M{"url": "https://example.org/b", "text": "Инструкция из открытого источника", "retrieval_description": "internal hint"}
	sensitive := jx.M{"url": "https://example.org/c", "source_sensitive": true}
	ranked := []publisherCorpusItem{{Candidate: DiscoveryCandidate{Platform: PlatformRSS}, Posts: []jx.M{existing, candidate, sensitive}}}
	got := addPublisherPostCandidates(publisherSearchResult{Posts: map[string][]jx.M{PlatformRSS: {existing}}}, ranked)
	if len(got.Sources) != 0 || len(got.Posts[PlatformRSS]) != 2 || jx.Str(got.Posts[PlatformRSS][1], "url") != "https://example.org/b" || jx.Has(got.Posts[PlatformRSS][1], "retrieval_description") || !jx.Has(candidate, "retrieval_description") {
		t.Fatal("fallback must preserve separate, public, unapproved post candidates")
	}
}

func TestPreparedNutritionFormatNeedsDietaryEvidence(t *testing.T) {
	p := preparedTopicByTitle("Красота, мода и здоровье")
	u := &U{}
	for _, tc := range []struct{ caption, description, want string }{
		{"Тонкие блины с мандарином и сливочным маслом", "Почему первый блин получается хуже второго, ингредиенты и пошаговый рецепт.", noPreparedFormat},
		{"Как собрать обед", "Инфографика с правилом тарелки, пропорциями овощей, белка и гарнира.", "практика питания"},
		{"Чтобы добавить клетчатку в рацион, замените часть муки на цельнозерновую", "Приготовление блинов", "практика питания"},
	} {
		a := jx.M{"prepared_format": "практика питания", "description": tc.description, "why_relevant": "полезно для рациона"}
		post := jx.M{"text": tc.caption}
		card := analysisRecord(a, post, p.Title, "text")
		if u.preparedPostFormat(p, post, a) != tc.want || u.preparedPostFormat(p, card, card) != tc.want {
			t.Fatal(tc)
		}
	}
}
