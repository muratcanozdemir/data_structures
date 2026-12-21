// Command oblivious counts what three layouts of memory cost in blocks fetched
// by a small cache: a search tree stored sorted, by levels and in van Emde Boas
// order; a matrix transpose done by rows and by halving; and a packed-memory
// array filled in four orders. Counts, not times, so that the numbers are the
// same on every machine.
package main

import (
	"flag"
	"fmt"
	"io"
	"math"
	"math/bits"
	"math/rand/v2"
	"os"
	"slices"

	"github.com/muratcanozdemir/data_structures/capstone/oblivious"
	"github.com/muratcanozdemir/data_structures/capstone/telemetry"
)

func main() {
	defer telemetry.Report()
	n := flag.Int("n", 1<<18, "keys in the search trees and in the array")
	flag.Parse()
	if err := run(*n, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "oblivious:", err)
		os.Exit(1)
	}
}

func run(n int, out io.Writer) error {
	if n < 1024 {
		return fmt.Errorf("n of %d is too few to show anything", n)
	}
	if err := search(n, out); err != nil {
		return err
	}
	transpose(n, out)
	fill(n, out)
	return nil
}

const lookups = 20000

// search: one tree of n keys, three layouts, and four sizes of block, in a cache
// of 16K words (a sixteenth of the tree or less).
func search(n int, out io.Writer) error {
	const cacheWords = 1 << 14
	keys := make([]uint64, n)
	for i := range keys {
		keys[i] = uint64(i)*3 + 1
	}
	fmt.Fprintf(out, "search: %d keys of a word each, a cache of %d words; blocks fetched per lookup, of random keys\n\n", n, cacheWords)
	fmt.Fprintf(out, "%5s %8s %8s %8s %12s\n", "B", "sorted", "bfs", "veb", "log_B(n)")
	var trees []*oblivious.Tree
	for _, l := range []oblivious.Layout{oblivious.Sorted, oblivious.BFS, oblivious.VEB} {
		t, err := oblivious.NewTree(keys, l)
		if err != nil {
			return err
		}
		trees = append(trees, t)
	}
	for _, b := range []int{2, 8, 32, 128} {
		fmt.Fprintf(out, "%5d", b)
		for _, t := range trees {
			r := rand.New(rand.NewPCG(1, 1))
			c := oblivious.NewCache(b, cacheWords)
			for i := 0; i < lookups/4; i++ {
				t.Search(keys[r.IntN(n)], c)
			}
			c.Reset()
			for i := 0; i < lookups; i++ {
				t.Search(keys[r.IntN(n)], c)
			}
			fmt.Fprintf(out, " %8.2f", float64(c.Misses())/lookups)
		}
		fmt.Fprintf(out, " %12.2f\n", math.Log2(float64(n))/math.Log2(float64(b)))
	}
	fmt.Fprintln(out)
	return nil
}

// transpose: a square matrix of about n words, in a cache of 4096 words.
func transpose(n int, out io.Writer) {
	const cacheWords = 4096
	side := 1 << ((bits.Len(uint(n)) - 1) / 2)
	fmt.Fprintf(out, "transpose: %d by %d words, a cache of %d words; blocks fetched\n\n", side, side, cacheWords)
	fmt.Fprintf(out, "%5s %10s %10s %10s\n", "B", "by rows", "by halving", "floor")
	for _, b := range []int{4, 16, 64} {
		var cost [2]int
		for i, f := range []func(a, b []uint64, rows, cols int, c *oblivious.Cache){oblivious.TransposeNaive, oblivious.Transpose} {
			a, dst := make([]uint64, side*side), make([]uint64, side*side)
			c := oblivious.NewCache(b, cacheWords)
			f(a, dst, side, side, c)
			cost[i] = c.Misses()
		}
		fmt.Fprintf(out, "%5d %10d %10d %10d\n", b, cost[0], cost[1], 2*side*side/b)
	}
	fmt.Fprintln(out)
}

// fill: n keys added in four orders to a packed-memory array, and to a sorted slice.
func fill(n int, out io.Writer) {
	fmt.Fprintf(out, "packed-memory array: %d keys added; keys written to make room, for each\n\n", n)
	fmt.Fprintf(out, "%-11s %10s %10s %12s %10s\n", "order", "pma/key", "slice/key", "slots/key", "scan B=16")
	r := rand.New(rand.NewPCG(2, 2))
	random := make([]uint64, n)
	for i := range random {
		random[i] = r.Uint64()
	}
	orders := []struct {
		name string
		key  func(i int) uint64
	}{
		{"ascending", func(i int) uint64 { return uint64(i) }},
		{"descending", func(i int) uint64 { return uint64(n - i) }},
		{"middle", func(i int) uint64 { return uint64(n + (i%2*2-1)*i/2) }},
		{"random", func(i int) uint64 { return random[i] }},
	}
	for _, o := range orders {
		p := oblivious.NewPMA()
		var sorted []uint64
		slice := 0
		for i := 0; i < n; i++ {
			k := o.key(i)
			p.Insert(k)
			at, _ := slices.BinarySearch(sorted, k)
			slice += len(sorted) - at // the keys after it move up
			sorted = slices.Insert(sorted, at, k)
		}
		c := oblivious.NewCache(16, 256)
		p.Ascend(0, func(uint64) bool { return true }, c)
		fmt.Fprintf(out, "%-11s %10.1f %10.1f %12.2f %10d\n", o.name, float64(p.Moves())/float64(n),
			float64(slice)/float64(n), float64(p.Cap())/float64(p.Len()), c.Misses())
	}
}
