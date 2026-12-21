// Command sched runs two jobs on work-stealing pools of different sizes and
// prints how the work was shared: for a loop whose items cost more as the
// index grows, how uneven the load is against cutting the loop into equal
// parts in advance, and for a tree of uneven shape, how many tasks ran where
// they were forked and how many were stolen. Counts of work, not times, so a
// busy machine changes the numbers a little and not their meaning.
package main

import (
	"flag"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"sync/atomic"

	"github.com/muratcanozdemir/data_structures/capstone/sched"
	"github.com/muratcanozdemir/data_structures/capstone/telemetry"
)

func main() {
	defer telemetry.Report()
	n := flag.Int("n", 20000, "items in the loop, and nodes in the tree")
	workers := flag.Int("workers", 8, "the most workers in a pool; pools of 1, 2, 4 and so on up to it are run")
	seed := flag.Uint64("seed", 1, "seed for the tree's shape and the workers' choice of victims")
	flag.Parse()
	if err := run(*n, *workers, *seed, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "sched:", err)
		os.Exit(1)
	}
}

var sink atomic.Uint64

// spin does about units steps of work that the compiler cannot remove.
func spin(units int) {
	x := uint64(units) | 1
	for range units {
		x ^= x << 13
		x ^= x >> 7
		x ^= x << 17
	}
	sink.Add(x & 1)
}

type node struct{ kids []*node }

// grow makes a tree of n nodes whose shape is uneven: each node splits what is
// left of its budget among a few children, mostly into one big part and some
// small ones, so that no way of cutting the tree in advance is even.
func grow(rng *rand.Rand, n int) *node {
	t := &node{}
	n--
	for n > 0 {
		take := n
		if n > 3 && rng.IntN(3) > 0 {
			take = 1 + rng.IntN(n/2+1)
		}
		t.kids = append(t.kids, grow(rng, take))
		n -= take
	}
	return t
}

func (t *node) size() int {
	n := 1
	for _, k := range t.kids {
		n += k.size()
	}
	return n
}

func (t *node) depth() int {
	d := 0
	for _, k := range t.kids {
		d = max(d, k.depth())
	}
	return d + 1
}

// visit does a unit of work on every node, one task a node.
func (t *node) visit(w *sched.Worker) {
	spin(40)
	tasks := make([]*sched.Task, len(t.kids))
	for i, k := range t.kids {
		tasks[i] = w.Fork(k.visit)
	}
	for _, task := range tasks {
		w.Join(task)
	}
}

func run(n, workers int, seed uint64, out io.Writer) error {
	if n < 100 {
		return fmt.Errorf("n of %d is too few to show anything", n)
	}
	if workers < 1 {
		return fmt.Errorf("workers of %d: a pool needs one", workers)
	}
	const per = 8 // an item of index i costs i/per steps, and one more
	cost := func(i int) int { return i/per + 1 }
	total := 0
	for i := range n {
		total += cost(i)
	}

	fmt.Fprintf(out, "loop: %d items, item i costing i/%d steps; the load is the work each worker did, as a multiple of an even share\n\n", n, per)
	fmt.Fprintf(out, "%8s %14s %14s %8s %7s\n", "workers", "cut in advance", "work stealing", "stolen", "parks")
	for w := 1; w <= workers; w *= 2 {
		// Equal numbers of items to each worker, as a loop that is not told
		// about its costs would be cut.
		heaviest := 0
		for k := range w {
			sum := 0
			for i := k * n / w; i < (k+1)*n/w; i++ {
				sum += cost(i)
			}
			heaviest = max(heaviest, sum)
		}
		p := sched.New(sched.Config{Workers: w, Seed: seed})
		done := make([]int, w) // each worker writes only its own place
		p.Do(func(root *sched.Worker) {
			root.For(0, n, 16, func(w *sched.Worker, lo, hi int) {
				for i := lo; i < hi; i++ {
					spin(cost(i))
					done[w.ID()] += cost(i)
				}
			})
		})
		p.Close()
		most, stolen, parked := 0, int64(0), int64(0)
		for i, s := range p.Stats() {
			most = max(most, done[i])
			stolen += s.Stolen
			parked += s.Parks
		}
		share := float64(total) / float64(w)
		fmt.Fprintf(out, "%8d %14.2f %14.2f %8d %7d\n", w, float64(heaviest)/share, float64(most)/share, stolen, parked)
	}

	tree := grow(rand.New(rand.NewPCG(seed, 99)), n)
	fmt.Fprintf(out, "\ntree: %d nodes, %d deep, one task for each, forked by its parent\n\n", tree.size(), tree.depth())
	fmt.Fprintf(out, "%8s %8s %8s %8s %8s %8s %8s\n", "workers", "tasks", "own", "stolen", "empty", "aborted", "parks")
	for w := 1; w <= workers; w *= 2 {
		p := sched.New(sched.Config{Workers: w, Seed: seed})
		p.Do(tree.visit)
		p.Close()
		var sum sched.WorkerStats
		var run int64
		for _, s := range p.Stats() {
			sum.Own += s.Own + s.Injected
			sum.Stolen += s.Stolen
			sum.Empty += s.Empty
			sum.Aborted += s.Aborted
			sum.Parks += s.Parks
			run += s.Run()
		}
		fmt.Fprintf(out, "%8d %8d %8d %8d %8d %8d %8d\n", w, run, sum.Own, sum.Stolen, sum.Empty, sum.Aborted, sum.Parks)
	}
	return nil
}
