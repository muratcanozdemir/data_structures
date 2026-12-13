package trie

import (
	"slices"
	"testing"
)

func TestComplete(t *testing.T) {
	var tree Trie
	for id, name := range []string{"main", "market", "mall", "main", "mill", "éclair", "ma"} {
		tree.Insert(name, id)
	}
	for _, c := range []struct {
		prefix string
		limit  int
		want   []int
	}{
		{"ma", 10, []int{6, 0, 3, 2, 1}}, // ma, main twice, mall, market
		{"ma", 2, []int{6, 0}},
		{"mai", 1, []int{0}}, // names shared by several IDs are cut too
		{"m", 10, []int{6, 0, 3, 2, 1, 4}},
		{"é", 10, []int{5}},
		{"", 3, []int{6, 0, 3}},
		{"main", 10, []int{0, 3}},
		{"mainly", 10, nil},
		{"z", 10, nil},
		{"m", 0, nil},
	} {
		if got := tree.Complete(c.prefix, c.limit); !slices.Equal(got, c.want) {
			t.Errorf("%q, %d: %v, want %v", c.prefix, c.limit, got, c.want)
		}
	}
}
