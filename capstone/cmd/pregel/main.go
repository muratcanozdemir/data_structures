// Command pregel runs three graph algorithms written for one vertex and prints
// what each cost: how many supersteps it took, what combining messages saves,
// how the traffic between workers grows with their number, and what a lost
// worker costs at different distances between checkpoints.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"math/rand/v2"
	"os"

	"github.com/muratcanozdemir/data_structures/capstone/pregel"
	"github.com/muratcanozdemir/data_structures/capstone/telemetry"
)

func main() {
	defer telemetry.Report()
	n := flag.Int("n", 10000, "vertices")
	degree := flag.Int("degree", 8, "edges from each vertex, on average")
	seed := flag.Uint64("seed", 1, "seed for the graph")
	flag.Parse()
	if err := run(*n, *degree, *seed, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "pregel:", err)
		os.Exit(1)
	}
}

// random is a graph with the same edges in both directions.
func random[V any](n, degree int, seed uint64) []pregel.Vertex[V] {
	rng := rand.New(rand.NewPCG(seed, 1))
	g := make([]pregel.Vertex[V], n)
	for i := range g {
		g[i].ID = i
	}
	for range n * degree / 2 {
		a, b, w := rng.IntN(n), rng.IntN(n), float64(1+rng.IntN(100))
		g[a].Edges = append(g[a].Edges, pregel.Edge{To: b, Weight: w})
		g[b].Edges = append(g[b].Edges, pregel.Edge{To: a, Weight: w})
	}
	return g
}

func run(n, degree int, seed uint64, w io.Writer) error {
	if n < 10 || degree < 1 {
		return errors.New("need at least 10 vertices and 1 edge each")
	}
	g := random[float64](n, degree, seed)

	fmt.Fprintf(w, "algorithms: %d vertices, about %d edges each, 4 workers\n", n, degree)
	fmt.Fprintf(w, "  %-16s %10s %12s %12s\n", "", "supersteps", "sent", "delivered")
	row := func(name string, s pregel.Stats) {
		fmt.Fprintf(w, "  %-16s %10d %12d %12d\n", name, s.Supersteps, s.Sent, s.Delivered)
	}
	ranks, rankCfg := pregel.PageRank(0.85, 1e-6)
	_, stats, err := pregel.Run(g, ranks, rankCfg)
	if err != nil {
		return err
	}
	row("PageRank", stats)
	paths, pathCfg := pregel.ShortestPaths(0)
	_, stats, err = pregel.Run(g, paths, pathCfg)
	if err != nil {
		return err
	}
	row("shortest paths", stats)
	components, compCfg := pregel.Components()
	_, stats, err = pregel.Run(random[int](n, degree, seed), components, compCfg)
	if err != nil {
		return err
	}
	row("components", stats)

	fmt.Fprintln(w, "workers: PageRank, messages that cross from one worker to another")
	for _, workers := range []int{1, 2, 8, 32} {
		cfg := rankCfg
		cfg.Workers = workers
		_, stats, err := pregel.Run(g, ranks, cfg)
		if err != nil {
			return err
		}
		plain := cfg
		plain.Combine = nil
		_, without, err := pregel.Run(g, ranks, plain)
		if err != nil {
			return err
		}
		fmt.Fprintf(w, "  %2d workers: %d combined, %d not\n", workers, stats.Remote, without.Remote)
	}

	fmt.Fprintln(w, "loss: PageRank, one worker lost at superstep 9")
	for _, every := range []int{1, 4, 16} {
		cfg := rankCfg
		cfg.CheckpointEvery = every
		lost := false
		cfg.Lose = func(step int) (int, bool) {
			if step != 9 || lost {
				return 0, false
			}
			lost = true
			return 1, true
		}
		_, stats, err := pregel.Run(g, ranks, cfg)
		if err != nil {
			return err
		}
		fmt.Fprintf(w, "  a checkpoint every %2d: %d supersteps run, %d checkpoints written\n", every, stats.Supersteps, stats.Checkpoints)
	}
	return nil
}
