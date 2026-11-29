package posta

import (
	"testing"

	"posta/internal/jx"
)

// Один пост с источника: подсчёт записей темы из источника и отсев кандидатов взятых источников.
func TestSourcePoolCount(t *testing.T) {
	pool := []jx.M{
		{"topic": "Мемы", "source_key": "tg:a", "source": "A"},
		{"topic": " мемы ", "source_key": "tg:a", "source": "A"},
		{"topic": "Мемы", "source_key": "tg:b", "source": "B"},
		{"topic": "Города", "source_key": "tg:a", "source": "A"},
	}
	if n := sourcePoolCount(pool, "мемы", "tg:a"); n != 2 {
		t.Fatalf("тема «мемы», источник tg:a: want 2, got %d", n)
	}
	if n := sourcePoolCount(pool, "Мемы", "tg:b"); n != 1 {
		t.Fatalf("источник tg:b: want 1, got %d", n)
	}
	if n := sourcePoolCount(pool, "Мемы", "tg:c"); n != 0 {
		t.Fatalf("чужой источник: want 0, got %d", n)
	}
}

func TestDropTakenSources(t *testing.T) {
	items := []jx.M{{"source_key": "tg:a", "image": "1"}, {"source_key": "tg:b", "image": "2"}, {"source_key": "tg:a", "image": "3"}}
	out := dropTakenSources(items, map[string]bool{"tg:a": true})
	if len(out) != 1 || jx.Str(out[0], "image") != "2" {
		t.Fatalf("после отсева остаётся только tg:b, got %v", out)
	}
	if got := dropTakenSources(items, nil); len(got) != 3 {
		t.Fatalf("без взятых источников список не меняется, got %d", len(got))
	}
}

func TestSourcePoolLimitRelaxesOnlyWhileFeedIsSparse(t *testing.T) {
	if got := sourcePoolLimit(1, 50, 0); got != 2 {
		t.Fatalf("empty feed limit: want 2, got %d", got)
	}
	if got := sourcePoolLimit(1, 50, 24); got != 2 {
		t.Fatalf("sparse feed limit: want 2, got %d", got)
	}
	if got := sourcePoolLimit(1, 50, 25); got != 1 {
		t.Fatalf("half-full feed limit: want 1, got %d", got)
	}
}

func TestLiteralIntentSourceLimitsAndRejectionHistory(t *testing.T) {
	pool := []jx.M{
		{"topic": "C", "source_key": "tg:a"},
		{"topic": "C++", "source_key": "tg:a"},
		{"topic": " c++ ", "source_key": "tg:a"},
		{"topic": "C#", "source_key": "tg:a"},
		{"topic": "C++ ? без рекламы", "source_key": "tg:a"},
	}
	u := &U{ID: "test-owner"}
	for query, want := range map[string]int{"C": 1, "C++": 2, "C#": 1, "C++ ? без рекламы": 1} {
		if sourcePoolCount(pool, query, "tg:a") != want || topicPoolCount(pool, query) != want {
			t.Fatalf("wrong profile count for %q", query)
		}
	}
	rest, rejected := map[string]bool{}, map[string]bool{}
	for _, query := range []string{"C", "C++", "C#", "C++ ? без рекламы", "C++ + Linux"} {
		r, k := sourceRestKey("test-owner", query), u.rejectedPostsKey(query)
		if rest[r] || rejected[k] {
			t.Fatalf("profile cache collision for %q", query)
		}
		rest[r], rejected[k] = true, true
	}
	if sourceRestKey("test-owner", " C++ ") != sourceRestKey("test-owner", "c++") ||
		u.rejectedPostsKey(" C++ ") != u.rejectedPostsKey("c++") ||
		sourceRestKey("other-owner", "c++") == sourceRestKey("test-owner", "c++") {
		t.Fatal("profile equivalence or owner isolation broken")
	}
}
