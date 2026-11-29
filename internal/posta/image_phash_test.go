package posta

import (
	"fmt"
	"strings"
	"testing"
)

func TestPhashDistanceAndFindInvalidAndNear(t *testing.T) {
	zero := strings.Repeat("0", 64)
	one := strings.Repeat("0", 63) + "1"
	far := strings.Repeat("f", 64)
	for _, tc := range []struct {
		a, b string
		want int
	}{
		{zero, zero, 0}, {zero, one, 1}, {zero, far, 256},
		{far, strings.ToUpper(far), 0}, {zero, "bad", 256},
		{zero, strings.Repeat("g", 64), 256},
	} {
		if got := PhashDistance(tc.a, tc.b); got != tc.want {
			t.Fatalf("distance=%d want=%d", got, tc.want)
		}
	}
	known := map[string]bool{far: true, "invalid": true, one: true}
	if key, ok := PhashFind(zero, known); !ok || key != one {
		t.Fatalf("near hash not found: %q %v", key, ok)
	}
	if _, ok := PhashFind("invalid", known); ok {
		t.Fatal("invalid query matched")
	}
	delete(known, one)
	if _, ok := PhashFind(zero, known); ok {
		t.Fatal("distant hash matched")
	}
}

func BenchmarkPhashFindNoMatch(b *testing.B) {
	known := make(map[string]bool, 1000)
	for i := range 1000 {
		known[fmt.Sprintf("%064x", i)] = true
	}
	query := strings.Repeat("f", 64)
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		if _, ok := PhashFind(query, known); ok {
			b.Fatal("unexpected match")
		}
	}
}
