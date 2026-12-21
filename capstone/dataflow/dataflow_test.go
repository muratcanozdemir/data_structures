package dataflow

import (
	"maps"
	"math/rand/v2"
	"testing"
)

type edge = Pair[int, int] // from, to

func reachable(g *Graph) (*Source[edge], *Source[int], *View[int]) {
	edges, starts := Input[edge](g), Input[int](g)
	out := Iterate(starts.Stream, edges.Stream, func(x *Stream[int], e *Stream[edge]) *Stream[int] {
		at := Map(x, func(n int) Pair[int, bool] { return Pair[int, bool]{n, true} })
		return Map(Join(e, at), func(p Pair[int, Both[int, bool]]) int { return p.Value.Left })
	})
	return edges, starts, Output(out)
}

// search is reachability worked out from nothing.
func search(edges Z[edge], starts Z[int]) Z[int] {
	seen := Z[int]{}
	var todo []int
	visit := func(n int) {
		if seen[n] == 0 {
			seen[n] = 1
			todo = append(todo, n)
		}
	}
	for n := range starts {
		visit(n)
	}
	for len(todo) > 0 {
		n := todo[0]
		todo = todo[1:]
		for e := range edges {
			if e.Key == n {
				visit(e.Value)
			}
		}
	}
	return seen
}

// Edges and starting points come and go, several at a step; the view must
// always be what a search from nothing finds, and its changes must add up to
// it.
func TestReachability(t *testing.T) {
	for seed := range uint64(60) {
		rng := rand.New(rand.NewPCG(seed, 1))
		nodes := 3 + rng.IntN(10)
		g := New()
		edges, starts, view := reachable(g)
		haveEdges, haveStarts, added := Z[edge]{}, Z[int]{}, Z[int]{}
		for step := range 120 {
			for range rng.IntN(4) {
				if e := (edge{rng.IntN(nodes), rng.IntN(nodes)}); haveEdges[e] > 0 && rng.IntN(2) == 0 {
					edges.Delete(e)
					haveEdges.Add(e, -1)
				} else {
					edges.Insert(e)
					haveEdges.Add(e, 1)
				}
			}
			if rng.IntN(5) == 0 {
				if n := rng.IntN(3); haveStarts[n] > 0 {
					starts.Delete(n)
					haveStarts.Add(n, -1)
				} else {
					starts.Insert(n)
					haveStarts.Add(n, 1)
				}
			}
			g.Step()
			added.Merge(view.Changed(), 1)
			want := search(haveEdges, haveStarts)
			if !maps.Equal(view.All(), want) || !maps.Equal(added, want) {
				t.Fatalf("seed %d step %d: view %v, changes add to %v, want %v (edges %v, starts %v)",
					seed, step, view.All(), added, want, haveEdges, haveStarts)
			}
		}
	}
}

// A cycle that loses its way in must vanish, though each node in it still has
// an edge from another: counting the reasons for a record would keep it.
func TestCycleCutOff(t *testing.T) {
	g := New()
	edges, starts, view := reachable(g)
	starts.Insert(0)
	for _, e := range []edge{{0, 1}, {1, 2}, {2, 3}, {3, 1}} {
		edges.Insert(e)
	}
	g.Step()
	if len(view.All()) != 4 {
		t.Fatal(view.All())
	}
	edges.Delete(edge{0, 1})
	g.Step()
	if !maps.Equal(view.All(), Z[int]{0: 1}) {
		t.Fatal(view.All())
	}
}

type sale struct {
	shop   string
	amount int
}

// totals is the money taken in each region, from sales by shop and the region
// each shop is in.
func totals(g *Graph) (*Source[sale], *Source[Pair[string, string]], *View[Pair[string, int]]) {
	sales, shops := Input[sale](g), Input[Pair[string, string]](g)
	byShop := Map(Filter(sales.Stream, func(s sale) bool { return s.amount > 0 }),
		func(s sale) Pair[string, int] { return Pair[string, int]{s.shop, s.amount} })
	byRegion := Map(Join(byShop, shops.Stream), func(p Pair[string, Both[int, string]]) Pair[string, int] {
		return Pair[string, int]{p.Value.Right, p.Value.Left}
	})
	sum := Reduce(byRegion, func(_ string, amounts Z[int]) (total int) {
		for amount, n := range amounts {
			total += amount * n
		}
		return total
	})
	return sales, shops, Output(sum)
}

func TestJoinAndReduce(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	names := []string{"a", "b", "c", "d"}
	g := New()
	sales, shops, view := totals(g)
	have, region := Z[sale]{}, map[string]string{}
	for step := range 500 {
		for range rng.IntN(5) {
			if s := (sale{names[rng.IntN(4)], rng.IntN(5) - 1}); have[s] > 0 && rng.IntN(2) == 0 {
				sales.Delete(s)
				have.Add(s, -1)
			} else {
				sales.Insert(s)
				have.Add(s, 1)
			}
		}
		if rng.IntN(6) == 0 { // a shop opens or moves
			shop, to := names[rng.IntN(4)], names[rng.IntN(2)]
			if old, ok := region[shop]; ok {
				shops.Delete(Pair[string, string]{shop, old})
			}
			region[shop] = to
			shops.Insert(Pair[string, string]{shop, to})
		}
		g.Step()
		sum, some := map[string]int{}, map[string]bool{}
		for s, n := range have {
			if r, ok := region[s.shop]; ok && s.amount > 0 {
				sum[r] += s.amount * n
				some[r] = true
			}
		}
		want := Z[Pair[string, int]]{}
		for r := range some {
			want.Add(Pair[string, int]{r, sum[r]}, 1)
		}
		if !maps.Equal(view.All(), want) {
			t.Fatalf("step %d: %v, want %v", step, view.All(), want)
		}
	}
}

// A join of a stream with itself must count each pair once.
func TestSelfJoin(t *testing.T) {
	g := New()
	in := Input[Pair[int, int]](g)
	out := Output(Join(in.Stream, in.Stream))
	in.Insert(Pair[int, int]{1, 10})
	in.Insert(Pair[int, int]{1, 20})
	g.Step()
	if len(out.All()) != 4 {
		t.Fatal(out.All())
	}
	in.Delete(Pair[int, int]{1, 10})
	g.Step()
	if len(out.All()) != 1 {
		t.Fatal(out.All())
	}
}

// The work for a change must not grow with what is already there.
func TestWorkIsForTheChange(t *testing.T) {
	cost := func(size int) int {
		g := New()
		sales, shops, _ := totals(g)
		for i := range size {
			shop := string(rune('A' + i))
			shops.Insert(Pair[string, string]{shop, shop})
			sales.Insert(sale{shop, 1})
		}
		g.Step()
		before := g.Work()
		sales.Insert(sale{"A", 2})
		g.Step()
		return g.Work() - before
	}
	if small, large := cost(10), cost(1000); small != large {
		t.Errorf("one sale cost %d records with 10 shops and %d with 1000", small, large)
	}
}

func TestOutsideStreamIsRefused(t *testing.T) {
	g := New()
	seed, other := Input[int](g), Input[int](g)
	Iterate(seed.Stream, other.Stream, func(x, _ *Stream[int]) *Stream[int] { return Concat(x, other.Stream) })
	defer func() {
		if recover() == nil {
			t.Error("a body read from outside")
		}
	}()
	seed.Insert(1)
	g.Step()
}
