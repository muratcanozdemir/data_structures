// Command hnsw measures the vector index against comparing with every vector:
// how many of the true nearest ten it finds, and how much faster.
package main

import (
	"flag"
	"fmt"
	"math/rand/v2"
	"slices"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/hnsw"
	"github.com/muratcanozdemir/data_structures/capstone/telemetry"
)

func main() {
	defer telemetry.Report()
	n := flag.Int("n", 20000, "vectors stored")
	dim := flag.Int("dim", 64, "numbers in a vector")
	queries := flag.Int("queries", 500, "searches timed")
	flag.Parse()

	for _, data := range []struct {
		name string
		make func(*rand.Rand, int, int) [][]float32
	}{{"clustered", hnsw.Clustered}, {"uniform", hnsw.Uniform}} {
		all := data.make(rand.New(rand.NewPCG(1, 2)), *n+*queries, *dim)
		ix := hnsw.New(*dim, 16, 200, 3)
		start := time.Now()
		for _, v := range all[:*n] {
			ix.Add(v)
		}
		fmt.Printf("\n%s: %d vectors of %d numbers, built in %.1f s\n",
			data.name, *n, *dim, time.Since(start).Seconds())

		asked := all[*n:]
		truth := make([][]hnsw.Result, len(asked))
		start = time.Now()
		for i, q := range asked {
			truth[i] = ix.Exact(q, 10)
		}
		exact := time.Since(start) / time.Duration(len(asked))
		fmt.Printf("%-12s %9s %12s %9s\n", "", "found", "per query", "speed-up")
		fmt.Printf("%-12s %8.1f%% %12v %8.1fx\n", "every one", 100.0, exact.Round(time.Microsecond), 1.0)

		for _, ef := range []int{10, 40, 160, 640} {
			got := make([][]hnsw.Result, len(asked))
			start = time.Now()
			for i, q := range asked {
				got[i] = ix.Search(q, 10, ef)
			}
			each := time.Since(start) / time.Duration(len(asked))
			found := 0
			for i := range asked {
				for _, r := range got[i] {
					if slices.Contains(truth[i], r) {
						found++
					}
				}
			}
			fmt.Printf("ef %-9d %8.1f%% %12v %8.1fx\n", ef, 100*float64(found)/float64(10*len(asked)),
				each.Round(time.Microsecond), float64(exact)/float64(each))
		}
	}
}
