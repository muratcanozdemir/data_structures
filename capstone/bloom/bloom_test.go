package bloom

import (
	"encoding/hex"
	"strconv"
	"testing"
)

func TestNoFalseNegativesAndFewFalsePositives(t *testing.T) {
	const items = 10_000
	f := New(items, 0.01)
	repeats := 0
	for i := range items {
		if !f.Add("in" + strconv.Itoa(i)) {
			repeats++ // a false positive while filling
		}
	}
	if repeats > items/100 {
		t.Errorf("%d new items were taken for old ones", repeats)
	}
	for i := range items {
		if f.Add("in" + strconv.Itoa(i)) {
			t.Fatalf("item %d was forgotten", i)
		}
	}
	wrong := 0
	for i := range items {
		if f.Contains("out" + strconv.Itoa(i)) {
			wrong++
		}
	}
	if rate := float64(wrong) / items; rate > 0.02 {
		t.Errorf("false positive rate %.3f, asked for 0.01", rate)
	}
}

func TestTinyFilters(t *testing.T) {
	for _, f := range []*Filter{New(0, 0.01), New(-5, 0.5), New(1, 1)} {
		if !f.Add("x") || f.Add("x") {
			t.Errorf("%+v: an item should be new exactly once", f)
		}
	}
}

// Stored filters, such as those in lsm's tables, are read back by later builds.
func TestStoredBytesDoNotChange(t *testing.T) {
	f := Load(make([]byte, 16), 7)
	keys := []string{"", "a", "apple", "zebra"}
	for _, key := range keys {
		f.Add(key)
	}
	if got := hex.EncodeToString(f.Bytes()); got != "0836026070c000820500380611800801" {
		t.Errorf("bytes are %s", got)
	}
	for _, key := range keys {
		if !Load(f.Bytes(), 7).Contains(key) {
			t.Errorf("%q was lost on loading", key)
		}
	}
}
