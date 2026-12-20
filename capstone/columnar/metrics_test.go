package columnar

import (
	"testing"
)

func TestSkippedChunksAreCounted(t *testing.T) {
	table, err := NewTable("t", Column{Name: "n"})
	if err != nil {
		t.Fatal(err)
	}
	if err := table.Insert(int64(1)); err != nil {
		t.Fatal(err)
	}
	before := skipped.Value()
	_, stats, err := table.QueryStats("SELECT n FROM t WHERE n > 5")
	if err != nil || stats.Skipped != 1 || skipped.Value() != before+1 {
		t.Error(stats, skipped.Value()-before, err)
	}
}
