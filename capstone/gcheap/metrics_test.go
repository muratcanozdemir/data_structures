package gcheap

import "testing"

func TestFreedObjectsAreCounted(t *testing.T) {
	h := New(1)
	if _, err := h.Alloc(1); err != nil {
		t.Fatal(err)
	}
	before := freed.Value()
	if _, err := h.Collect(); err != nil || freed.Value() != before+1 {
		t.Error(freed.Value()-before, err)
	}
}
