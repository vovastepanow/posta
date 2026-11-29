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
	index := indexCalendarRepeats(history)
	hit := a.calendarDuplicateIndexed(jx.M{"text": text}, index["wanted"], map[string]string{})
	if jx.Str(hit, "url") != "first" || jx.Int(hit, "at") != 2 {
		t.Fatalf("unexpected match %+v", hit)
	}
	if a.calendarDuplicateIndexed(jx.M{"text": text}, index["missing"], map[string]string{}) != nil {
		t.Fatal("duplicate crossed channel boundary")
	}
}
