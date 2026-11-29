package posta

import (
	"testing"

	"posta/internal/jx"
)

func TestCalendarOccupiedSlotBoundaries(t *testing.T) {
	taken := []int64{1000, 2000, 3000}
	for at, want := range map[int64]bool{939: false, 940: true, 1000: true, 1060: true, 1061: false, 1940: true, 3060: true, 3061: false} {
		if got := calendarSlotOccupied(taken, at); got != want {
			t.Errorf("at=%d got %v want %v", at, got, want)
		}
	}
}

func TestCalendarRepeatIndexRetainsChannelAndHistoryOrder(t *testing.T) {
	a := &App{}
	text := "Достаточно длинный текст для сравнения публикаций"
	history := []jx.M{
		{"channel": "other", "text": text, "at": 3},
		{"channel": "wanted", "text": text, "at": 2, "url": "first"},
		{"channel": "wanted", "text": text, "at": 1, "url": "second"},
	}
	check := a.CalendarDuplicateChecker(history)
	hit := check(jx.M{"text": text}, "wanted")
	if jx.Str(hit, "url") != "first" || jx.Int(hit, "at") != 2 {
		t.Fatalf("unexpected match %+v", hit)
	}
	if check(jx.M{"text": text}, "missing") != nil {
		t.Fatal("duplicate crossed channel boundary")
	}
}

func TestCalendarPlanRetainsRankingAndChannelRules(t *testing.T) {
	a := &App{}
	channelA := &Channel{ID: "a", ChatTitle: "A"}
	channelB := &Channel{ID: "b", ChatTitle: "B"}
	video := func(key string, rank int) jx.M {
		return jx.M{"item_key": key, "image": "https://example.org/" + key + ".jpg", "video": "https://example.org/" + key + ".mp4", "relevance": rank}
	}
	text := func(key, body string, rank int) jx.M {
		return jx.M{"item_key": key, "text_post": true, "text": body, "relevance": rank}
	}
	duplicate := "A long publication that already appeared on channel A"
	candidates := []jx.M{
		text("tail", "The final distinct text publication for this plan", 94),
		video("v2", 97),
		{"item_key": "pending", "image": "https://example.org/pending.jpg", "video_via": "tgu", "video_page": "https://t.me/test/1", "relevance": 100},
		video("v3", 96),
		text("duplicate", duplicate, 99),
		text("break", "A different text publication between the videos", 95),
		video("v1", 98),
	}
	history := []jx.M{{"channel": "a", "text": duplicate, "at": 1}}
	slots := []FillSlot{{At: 100, Channel: channelA}, {At: 200, Channel: channelA}, {At: 300, Channel: channelA}, {At: 400, Channel: channelB}, {At: 500, Channel: channelA}, {At: 600, Channel: channelA}}
	want := []string{"v1", "v2", "break", "duplicate", "v3", "tail"}
	plan := a.CalendarPlanPick(slots, candidates, history, len(slots))
	if len(plan) != len(want) {
		t.Fatalf("plan length %d, want %d: %+v", len(plan), len(want), plan)
	}
	for i, key := range want {
		if got := jx.Str(plan[i], "item_key"); got != key {
			t.Errorf("slot %d: got %q, want %q", i, got, key)
		}
		if got := jx.Str(plan[i], "channel"); got != slots[i].Channel.ID {
			t.Errorf("slot %d assigned to %q", i, got)
		}
	}
	if jx.Str(candidates[0], "item_key") != "tail" {
		t.Fatal("candidate input order changed")
	}
}
