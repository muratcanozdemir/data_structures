package sketch

import (
	"math"
	"slices"
	"strconv"
	"testing"
)

func TestCountMinNeverUndercounts(t *testing.T) {
	c := NewCountMin()
	total := 0
	for i := range 5000 {
		for range 1 + 1000/(i+1) { // a few items are common, most are rare
			c.Add(strconv.Itoa(i))
			total++
		}
	}
	for i := range 5000 {
		truth := uint64(1 + 1000/(i+1))
		// Over by more than e/width of the total is very unlikely.
		if got := c.Estimate(strconv.Itoa(i)); got < truth || got > truth+uint64(math.E/width*float64(total))+1 {
			t.Fatalf("item %d: %d, truly %d of %d", i, got, truth, total)
		}
	}
	if c.Total != uint64(total) || NewCountMin().Estimate("x") != 0 {
		t.Errorf("total %d, want %d", c.Total, total)
	}
}

func TestCountMinCloneAndValid(t *testing.T) {
	c := NewCountMin()
	c.Add("a")
	copied := c.Clone()
	c.Add("a")
	if copied.Estimate("a") != 1 || copied.Total != 1 || !copied.Valid() {
		t.Errorf("the copy followed the original: %d", copied.Estimate("a"))
	}
	for _, bad := range []*CountMin{nil, {}, {Rows: make([]uint64, 3)}} {
		if bad.Valid() {
			t.Errorf("%v passed", bad)
		}
	}
}

func near(t *testing.T, got uint64, want int) {
	t.Helper()
	if math.Abs(float64(got)-float64(want)) > 0.05*float64(want) {
		t.Errorf("counted %d, truly %d", got, want)
	}
}

func TestHyperLogLog(t *testing.T) {
	for _, n := range []int{0, 10, 1000, 10_000, 200_000} {
		h := NewHyperLogLog()
		for i := range n {
			h.Add(strconv.Itoa(i))
		}
		near(t, h.Count(), n)
		before := slices.Clone(h)
		for i := range min(n, 1000) {
			h.Add(strconv.Itoa(i))
		}
		if !slices.Equal(h, before) {
			t.Errorf("%d items: seeing one again changed the estimate", n)
		}
	}
}

// Merging gives exactly what one estimator would have held after both streams.
func TestHyperLogLogMerge(t *testing.T) {
	a, b, both := NewHyperLogLog(), NewHyperLogLog(), NewHyperLogLog()
	for i := range 30_000 {
		item := strconv.Itoa(i)
		if i < 20_000 {
			a.Add(item)
		}
		if i >= 10_000 {
			b.Add(item)
		}
		both.Add(item)
	}
	a.Merge(b)
	if !slices.Equal(a, both) {
		t.Error("the merge differs from one estimator of everything")
	}
	a.Merge(HyperLogLog{}) // one from elsewhere with the wrong size
	near(t, a.Count(), 30_000)
}
