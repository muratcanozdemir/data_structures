// Command dataflow keeps two queries up to date as their input changes and
// compares the work with running them again: totals of sales by region, over a
// join, and the nodes that can be reached in a graph, a fixed point.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"strconv"

	"github.com/muratcanozdemir/data_structures/capstone/dataflow"
	"github.com/muratcanozdemir/data_structures/capstone/telemetry"
)

func main() {
	defer telemetry.Report()
	n := flag.Int("n", 10000, "shops in the largest run")
	nodes := flag.Int("nodes", 200, "nodes in the graph")
	seed := flag.Uint64("seed", 1, "seed for the data")
	flag.Parse()
	if err := run(*n, *nodes, *seed, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "dataflow:", err)
		os.Exit(1)
	}
}

type (
	pair = dataflow.Pair[int, int]
	sale struct{ shop, id int }
)

// totals counts the sales in each region: shops are joined to their sales.
func totals(g *dataflow.Graph) (*dataflow.Source[sale], *dataflow.Source[pair], *dataflow.View[pair]) {
	sales, shops := dataflow.Input[sale](g), dataflow.Input[pair](g)
	byShop := dataflow.Map(sales.Stream, func(s sale) pair { return pair{Key: s.shop, Value: s.id} })
	byRegion := dataflow.Map(dataflow.Join(byShop, shops.Stream), func(p dataflow.Pair[int, dataflow.Both[int, int]]) pair {
		return pair{Key: p.Value.Right, Value: p.Value.Left}
	})
	count := dataflow.Reduce(byRegion, func(_ int, ids dataflow.Z[int]) (n int) {
		for _, times := range ids {
			n += times
		}
		return n
	})
	return sales, shops, dataflow.Output(count)
}

func reachable(g *dataflow.Graph) (*dataflow.Source[pair], *dataflow.Source[int], *dataflow.View[int]) {
	edges, starts := dataflow.Input[pair](g), dataflow.Input[int](g)
	out := dataflow.Iterate(starts.Stream, edges.Stream, func(x *dataflow.Stream[int], e *dataflow.Stream[pair]) *dataflow.Stream[int] {
		at := dataflow.Map(x, func(n int) dataflow.Pair[int, bool] { return dataflow.Pair[int, bool]{Key: n, Value: true} })
		return dataflow.Map(dataflow.Join(e, at), func(p dataflow.Pair[int, dataflow.Both[int, bool]]) int { return p.Value.Left })
	})
	return edges, starts, dataflow.Output(out)
}

// took is the records that one step takes in.
func took(g *dataflow.Graph) int {
	before := g.Work()
	g.Step()
	return g.Work() - before
}

func run(n, nodes int, seed uint64, w io.Writer) error {
	if n < 100 || nodes < 10 {
		return errors.New("need at least 100 shops and 10 nodes")
	}
	rng := rand.New(rand.NewPCG(seed, 1))

	fmt.Fprintln(w, "join: sales counted by region, 100 regions; records taken in")
	fmt.Fprintf(w, "  %8s %14s %14s %16s\n", "shops", "from nothing", "one sale more", "one shop moves")
	for _, shops := range []int{n / 100, n / 10, n} {
		g := dataflow.New()
		sales, placed, _ := totals(g)
		for i := range shops {
			placed.Insert(pair{Key: i, Value: i % 100})
			for j := range 3 {
				sales.Insert(sale{i, j})
			}
		}
		all := took(g)
		sales.Insert(sale{0, 3})
		one := took(g)
		placed.Delete(pair{Key: 1, Value: 1 % 100})
		placed.Insert(pair{Key: 1, Value: 2})
		fmt.Fprintf(w, "  %8d %14d %14d %16d\n", shops, all, one, took(g))
	}

	fmt.Fprintf(w, "fixed point: %d nodes in a ring, with %d shortcuts, reached from node 0\n", nodes, nodes/2)
	ring := func(skip int) (*dataflow.Graph, *dataflow.Source[pair], *dataflow.View[int]) {
		r := rand.New(rand.NewPCG(seed, 2))
		g := dataflow.New()
		edges, starts, view := reachable(g)
		starts.Insert(0)
		for i := range nodes {
			if i != skip {
				edges.Insert(pair{Key: i, Value: (i + 1) % nodes})
			}
		}
		for range nodes / 2 {
			edges.Insert(pair{Key: r.IntN(nodes), Value: r.IntN(nodes)})
		}
		return g, edges, view
	}
	g, edges, view := ring(-1)
	fmt.Fprintf(w, "  %-34s %8d records, %d reached\n", "from nothing:", took(g), len(view.All()))
	extra := pair{Key: rng.IntN(nodes), Value: rng.IntN(nodes)}
	edges.Insert(extra)
	fmt.Fprintf(w, "  %-34s %8d records\n", "one shortcut more:", took(g))
	for _, at := range []int{nodes - 2, 0} {
		edges.Delete(pair{Key: at, Value: at + 1})
		cost := took(g)
		fmt.Fprintf(w, "  %-34s %8d records, %d reached\n", "ring cut after node "+strconv.Itoa(at)+":", cost, len(view.All()))
		edges.Insert(pair{Key: at, Value: at + 1})
		g.Step()
	}
	return nil
}
