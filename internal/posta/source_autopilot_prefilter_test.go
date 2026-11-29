package posta

import (
	"math"
	"strings"
	"testing"

	"posta/internal/db"
	"posta/internal/jx"
)

func TestSourceEmbeddingCacheAndCosine(t *testing.T) {
	a := unpackSourceEmbedding(packSourceEmbedding([]float64{3, 4}))
	b := unpackSourceEmbedding(packSourceEmbedding([]float64{0, 5}))
	got, ok := sourceEmbeddingCosine(a, b)
	if !ok || math.Abs(got-.8) > .0001 {
		t.Fatalf("cosine %v, %v", got, ok)
	}
	for _, v := range [][]float64{nil, {0, 0}, {math.NaN(), 1}, {math.Inf(1), 0}} {
		if packSourceEmbedding(v) != nil {
			t.Fatalf("accepted invalid vector %v", v)
		}
	}
	if sourceEmbeddingKey("a", "text") == sourceEmbeddingKey("b", "text") {
		t.Fatal("model changes must invalidate the cache key")
	}
	if _, ok := sourceEmbeddingCosine(a, []float64{1}); ok {
		t.Fatal("accepted different dimensions")
	}
}

func TestSourceEmbeddingPrescreenNeverDiscardsMixedOrUncertain(t *testing.T) {
	low := &sourceEmbeddingScore{Model: "test", Posts: 6, Max: .20, Mean: .05}
	if !sourceEmbeddingShouldDefer(low, 25, true, 6) {
		t.Fatal("clearly low text-only candidate should be deferred once")
	}
	if sourceEmbeddingShouldDefer(low, 25, false, 6) || sourceEmbeddingShouldDefer(low, 25, true, 10) ||
		sourceEmbeddingShouldDefer(low, 0, true, 6) || sourceEmbeddingShouldDefer(nil, 25, true, 6) {
		t.Fatal("visual, incomplete, disabled or unknown sample deferred")
	}
	low.LexicalMatch = true
	if sourceEmbeddingShouldDefer(low, 25, true, 6) {
		t.Fatal("lexical evidence ignored")
	}
	if sourceEmbeddingLexicalMatch([]string{"smm"}, []string{"womensmma"}) ||
		!sourceEmbeddingLexicalMatch([]string{"smm"}, []string{"SMM: реальный кейс"}) {
		t.Fatal("lexical matching must use whole tokens")
	}
	v := [][]float64{{1, 0}, {0, 1}, {1, 0}, {0, 1}, {0, 1}, {0, 1}}
	mixed := sourceEmbeddingSummarize("test", v, false)
	if mixed == nil || mixed.Max != 1 || sourceEmbeddingShouldDefer(mixed, 25, true, 5) {
		t.Fatal("a good post must prevent deferral even if the others are irrelevant")
	}
}

func TestSourceEmbeddingLexicalAnchorsKeepContext(t *testing.T) {
	anchors := []string{"таргетированная реклама", "контент стратегия", "smm"}
	if sourceEmbeddingLexicalMatch(anchors, []string{"Реклама магазина пряжи и новый свитер", "Контент для любителей вязания"}) {
		t.Fatal("a generic word bypassed semantic screening")
	}
	if !sourceEmbeddingLexicalMatch(anchors, []string{"Разбор: таргетированная реклама для магазина пряжи"}) {
		t.Fatal("a real marketing case lost its positive anchor")
	}
}

func TestSourceReviewSensitiveRejectsAccountEvidence(t *testing.T) {
	for _, post := range []jx.M{
		{"source_sensitive": true},
		{"nsfw": true},
		{"safety": []string{"sensitive"}},
		{"attachment_recovered": true},
		{"fetched_via": "telegram_mtproto"},
	} {
		if !sourceReviewSensitive(post) {
			t.Fatalf("private or sensitive evidence admitted: %v", post)
		}
	}
	if sourceReviewSensitive(jx.M{"text": "ordinary public post"}) {
		t.Fatal("ordinary public text blocked")
	}
}

func TestOpenSourceEmbeddingInputsIgnoreLegacyTaxonomy(t *testing.T) {
	const intent = "C++ без рекламы"
	entry := &Topic{
		ID: openSearchProfileID(intent), Title: intent,
		About: "legacy description", Aliases: []string{"legacy alias"},
		Queries: []string{"legacy query"},
		Profile: &TopicProfile{V: TopicProfileVersion, Criteria: "legacy criteria", Queries: []string{"legacy profile"}},
	}
	a := &App{DB: &db.DB{}, catalog: &Catalog{idx: buildTopicIndex([]*Topic{entry})}}
	query, anchors, _ := a.sourceEmbeddingInputs(intent, nil)
	if query != intent || len(anchors) != 1 || anchors[0] != "c++ без рекламы" {
		t.Fatalf("legacy taxonomy leaked into embedding inputs: %q %v", query, anchors)
	}
	entry.Profile = &TopicProfile{V: TopicProfileVersion, OpenIntent: openSearchProfileKey(intent), Criteria: "разборы программирования", Exclude: "реклама", Queries: []string{"c++ tutorials"}}
	query, anchors, _ = a.sourceEmbeddingInputs(intent, nil)
	if !strings.Contains(query, "разборы программирования") || len(anchors) != 2 || anchors[1] != "c++ tutorials" {
		t.Fatalf("exact profile criteria missing: %q %v", query, anchors)
	}
}

func TestSourceEmbeddingTextOnlyRejectsUnresolvedAttachments(t *testing.T) {
	if !sourceEmbeddingTextOnly(jx.M{"text": "ordinary public post"}) {
		t.Fatal("ordinary text was excluded")
	}
	for _, post := range []jx.M{
		{"audio_local": "/cache/audio.mp3"},
		{"audio_url": "https://example.com/audio.mp3"},
		{"audios": []any{"https://example.com/audio.mp3"}},
		{"attachment_inventory_incomplete": true},
		{"gallery": []any{jx.M{"image": "https://example.com/photo.jpg"}}},
		{"expected_video_count": 1},
		{"image_local": "/cache/photo.jpg"},
	} {
		if sourceEmbeddingTextOnly(post) {
			t.Fatalf("media evidence treated as text-only: %v", post)
		}
	}
}
