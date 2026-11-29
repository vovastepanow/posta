package posta

import (
	"slices"
	"testing"
)

func TestStoredRowDeltaPreservesDuplicateIdentity(t *testing.T) {
	d := storedRowDelta[string]{stored: map[string][]storedPoolRow{
		"same": {{id: 11, position: 0}, {id: 12, position: 1}, {id: 13, position: 2}},
		"other": {{id: 14, position: 3}},
	}}
	if !d.keep("same", 0) || !d.keep("same", 2) || d.keep("new", 1) {
		t.Fatal("incorrect matching")
	}
	if !slices.Equal(d.movedIDs, []int64{12}) || !slices.Equal(d.positions, []int32{2}) {
		t.Fatalf("moved=%v positions=%v", d.movedIDs, d.positions)
	}
	removed := d.removedIDs()
	slices.Sort(removed)
	if !slices.Equal(removed, []int64{13, 14}) {
		t.Fatalf("removed=%v", removed)
	}
}
