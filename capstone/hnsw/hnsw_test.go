package hnsw

import (
	"math/rand/v2"
	"slices"
	"testing"
)

// recall is the share of the true nearest ten that Search finds.
func recall(t *testing.T, ix *Index, queries [][]float32, ef int) float64 {
	t.Helper()
	found, total := 0, 0
	for _, q := range queries {
		got := ix.Search(q, 10, ef)
		if !slices.IsSortedFunc(got, compare) {
			t.Fatalf("results out of order: %v", got)
		}
		for _, want := range ix.Exact(q, 10) {
			total++
			if slices.Contains(got, want) {
				found++
			}
		}
	}
	return float64(found) / float64(total)
}

func TestRecall(t *testing.T) {
	for name, make := range map[string]func(*rand.Rand, int, int) [][]float32{
		"uniform": Uniform, "clustered": Clustered,
	} {
		t.Run(name, func(t *testing.T) {
			r := rand.New(rand.NewPCG(1, 2))
			all := make(r, 3200, 24)
			ix := New(24, 12, 100, 3)
			for i, v := range all[:3000] {
				if id := ix.Add(v); id != i {
					t.Fatalf("id %d for vector %d", id, i)
				}
			}
			few, many := recall(t, ix, all[3000:], 10), recall(t, ix, all[3000:], 200)
			if many < 0.98 || many < few {
				t.Fatalf("recall %.3f at ef 10, %.3f at ef 200", few, many)
			}
		})
	}
}

func TestEveryVectorFindsItself(t *testing.T) {
	ix := New(16, 8, 100, 1)
	all := Clustered(rand.New(rand.NewPCG(4, 5)), 2000, 16)
	for _, v := range all {
		ix.Add(v)
	}
	missed := 0
	for i, v := range all {
		if got := ix.Search(v, 1, 50); got[0].ID != i {
			missed++
		}
	}
	if missed > 2 {
		t.Fatalf("%d of %d vectors cannot be found", missed, len(all))
	}
}

// Equal vectors are each other's only near neighbours, which can cut a graph
// into pieces.
func TestManyEqualVectors(t *testing.T) {
	ix := New(4, 4, 32, 1)
	for range 200 {
		ix.Add([]float32{1, 0, 0, 0})
	}
	other := ix.Add([]float32{0, 1, 0, 0})
	if got := ix.Search([]float32{0, 1, 0, 0}, 1, 16); got[0].ID != other {
		t.Fatalf("the different vector is lost: %v", got)
	}
	if got := ix.Search([]float32{1, 0, 0, 0}, 50, 64); len(got) != 50 || got[49].Distance != 0 {
		t.Fatalf("got %d equal vectors: %v", len(got), got)
	}
}

func TestSmallAndOdd(t *testing.T) {
	ix := New(2, 4, 16, 1)
	if got := ix.Search([]float32{1, 0}, 3, 10); got != nil {
		t.Fatalf("empty index: %v", got)
	}
	v := []float32{3, 4}
	ix.Add(v)
	v[0] = -1 // the index keeps its own copy
	ix.Add([]float32{0, 0})
	got := ix.Search([]float32{6, 8}, 10, 1)
	if len(got) != 2 || got[0].ID != 0 || got[0].Distance > 1e-6 || got[1].Distance != 1 {
		t.Fatalf("got %v", got)
	}
	if got := ix.Search([]float32{1, 0}, 0, 10); got != nil {
		t.Fatalf("k of 0: %v", got)
	}
}

func TestSameSeedSameGraph(t *testing.T) {
	build := func() *Index {
		ix := New(8, 4, 32, 7)
		for _, v := range Uniform(rand.New(rand.NewPCG(1, 1)), 500, 8) {
			ix.Add(v)
		}
		return ix
	}
	a, b := build(), build()
	for id := range a.links {
		if !slices.EqualFunc(a.links[id], b.links[id], slices.Equal) {
			t.Fatalf("vector %d linked differently", id)
		}
	}
}
