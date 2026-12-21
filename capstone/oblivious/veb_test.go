package oblivious

import (
	"math/rand/v2"
	"slices"
	"sort"
	"testing"
)

func keysOf(n int, r *rand.Rand) []uint64 {
	keys := make([]uint64, n)
	for i := range keys {
		keys[i] = r.Uint64N(1<<62) + 1
	}
	slices.Sort(keys)
	return slices.Compact(keys)
}

func TestSearchAgreesWithBinarySearch(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	for _, l := range []Layout{Sorted, BFS, VEB} {
		for _, n := range []int{0, 1, 2, 3, 4, 5, 7, 8, 15, 16, 100, 1000, 4097} {
			keys := keysOf(n, r)
			tree, err := NewTree(keys, l)
			if err != nil {
				t.Fatal(err)
			}
			questions := []uint64{0, 1, ^uint64(0)}
			for _, k := range keys {
				questions = append(questions, k, k-1, k+1)
			}
			for _, q := range questions {
				want := sort.Search(len(keys), func(i int) bool { return keys[i] >= q })
				rank, found := tree.Search(q, nil)
				if rank != want || found != (want < len(keys) && keys[want] == q) {
					t.Fatalf("%v, %d keys: search %d gave %d, %v; want %d", l, len(keys), q, rank, found, want)
				}
			}
		}
	}
}

func TestTopOfTheRange(t *testing.T) {
	// The padding is copies of the largest key, which here is the largest there is.
	keys := []uint64{5, 1 << 63, ^uint64(0) - 1, ^uint64(0)}
	for _, l := range []Layout{BFS, VEB} {
		tree, _ := NewTree(keys, l)
		for i, k := range keys {
			if rank, found := tree.Search(k, nil); rank != i || !found {
				t.Fatalf("%v: %d at %d, %v", l, k, rank, found)
			}
		}
		if rank, found := tree.Search(6, nil); rank != 1 || found {
			t.Fatalf("%v: 6 at %d, %v", l, rank, found)
		}
	}
}

func TestVEBOrderOfSevenKeys(t *testing.T) {
	tree, _ := NewTree([]uint64{1, 2, 3, 4, 5, 6, 7}, VEB)
	// The top level, then the left subtree (a node and its two leaves), then the right.
	if want := []uint64{4, 2, 1, 3, 6, 5, 7}; !slices.Equal(tree.slots, want) {
		t.Fatalf("%v, want %v", tree.slots, want)
	}
	tree, _ = NewTree([]uint64{1, 2, 3, 4, 5, 6, 7}, BFS)
	if want := []uint64{4, 2, 6, 1, 3, 5, 7}; !slices.Equal(tree.slots, want) {
		t.Fatalf("%v, want %v", tree.slots, want)
	}
}

func TestLayoutsKeepEveryKey(t *testing.T) {
	r := rand.New(rand.NewPCG(3, 4))
	keys := keysOf(5000, r)
	for _, l := range []Layout{BFS, VEB} {
		tree, _ := NewTree(keys, l)
		if tree.Len() != len(keys) || tree.Words() != 8191 || tree.Layout() != l {
			t.Fatalf("%v: %d keys, %d words", l, tree.Len(), tree.Words())
		}
		got := slices.Clone(tree.slots)
		slices.Sort(got)
		if !slices.Equal(slices.Compact(got), keys) {
			t.Fatalf("%v lost or invented a key", l)
		}
	}
}

func TestNotIncreasing(t *testing.T) {
	for _, keys := range [][]uint64{{2, 1}, {1, 1}} {
		if _, err := NewTree(keys, VEB); err != ErrOrder {
			t.Fatalf("%v: %v", keys, err)
		}
	}
}

// misses per search, over random present keys, after a warm-up.
func cost(tree *Tree, keys []uint64, block, words int) float64 {
	r := rand.New(rand.NewPCG(9, 9))
	c := NewCache(block, words)
	for i := 0; i < 2000; i++ {
		tree.Search(keys[r.IntN(len(keys))], c)
	}
	c.Reset()
	for i := 0; i < 4000; i++ {
		tree.Search(keys[r.IntN(len(keys))], c)
	}
	return float64(c.Misses()) / 4000
}

func TestVEBNeedsTheFewestBlocksAtEveryBlockSize(t *testing.T) {
	keys := make([]uint64, 1<<16-1)
	for i := range keys {
		keys[i] = uint64(i) * 3
	}
	var trees [3]*Tree
	for l := range trees {
		trees[l], _ = NewTree(keys, Layout(l))
	}
	// The tree takes 64K words and the cache 1K; the layouts are not told the block.
	for _, b := range []int{2, 4, 8, 16, 32} {
		sorted, bfs, veb := cost(trees[Sorted], keys, b, 1024), cost(trees[BFS], keys, b, 1024), cost(trees[VEB], keys, b, 1024)
		t.Logf("B=%2d sorted %5.2f  bfs %5.2f  veb %5.2f", b, sorted, bfs, veb)
		if veb >= sorted || veb >= bfs {
			t.Errorf("B=%d: veb %.2f is not below sorted %.2f and bfs %.2f", b, veb, sorted, bfs)
		}
	}
}
