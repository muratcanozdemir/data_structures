package vclock

import (
	"maps"
	"testing"
)

func TestMerge(t *testing.T) {
	a, b := Clock{"x": 3, "y": 1}, Clock{"y": 2, "z": 5}
	want := Clock{"x": 3, "y": 2, "z": 5}
	for _, got := range []Clock{a.Merge(b), b.Merge(a), a.Merge(b).Merge(b)} {
		if !maps.Equal(got, want) {
			t.Errorf("%v, want %v", got, want)
		}
	}
	if !maps.Equal(a, Clock{"x": 3, "y": 1}) || !maps.Equal(b, Clock{"y": 2, "z": 5}) {
		t.Errorf("merging changed its inputs: %v %v", a, b)
	}
	if got := Clock(nil).Merge(a); !maps.Equal(got, a) {
		t.Errorf("merging into nothing: %v", got)
	}
}

func TestDots(t *testing.T) {
	var c Clock
	second := Dot{"x", 2}
	if c.Covers(second) {
		t.Error("an empty clock covers a write")
	}
	after := c.With(second)
	if !after.Covers(second) || !after.Covers(Dot{"x", 1}) || after.Covers(Dot{"x", 3}) || after.Covers(Dot{"y", 1}) {
		t.Errorf("%v", after)
	}
	// An older write does not wind the clock back.
	if got := after.With(Dot{"x", 1}); got["x"] != 2 {
		t.Errorf("%v", got)
	}
}
