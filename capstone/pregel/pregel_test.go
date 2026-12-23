package pregel

import (
	"math"
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/muratcanozdemir/data_structures/capstone/disk"
)

func graph[V any](seed uint64, n, edges int, both bool) []Vertex[V] {
	rng := rand.New(rand.NewPCG(seed, 1))
	g := make([]Vertex[V], n)
	for i := range g {
		g[i].ID = i
	}
	for range edges {
		a, b, w := rng.IntN(n), rng.IntN(n), float64(rng.IntN(10))
		g[a].Edges = append(g[a].Edges, Edge{b, w})
		if both {
			g[b].Edges = append(g[b].Edges, Edge{a, w})
		}
	}
	return g
}

func values[V any](g []Vertex[V]) (out []V) {
	for _, v := range g {
		out = append(out, v.Value)
	}
	return out
}

// relax finds shortest paths the slow sure way.
func relax(g []Vertex[float64], source int) []float64 {
	d := slices.Repeat([]float64{math.Inf(1)}, len(g))
	d[source] = 0
	for range g {
		for _, v := range g {
			for _, e := range v.Edges {
				d[e.To] = min(d[e.To], d[v.ID]+e.Weight)
			}
		}
	}
	return d
}

func TestShortestPaths(t *testing.T) {
	for seed := range uint64(30) {
		g := graph[float64](seed, 60, 150, false)
		want := relax(g, 0)
		for _, workers := range []int{1, 3, 7, 100} {
			for _, combine := range []bool{true, false} {
				program, cfg := ShortestPaths(0)
				cfg.Workers = workers
				if !combine {
					cfg.Combine = nil
				}
				got, _, err := Run(g, program, cfg)
				if err != nil {
					t.Fatal(err)
				}
				if !slices.Equal(values(got), want) {
					t.Fatalf("seed %d, %d workers, combine %v: %v, want %v", seed, workers, combine, values(got), want)
				}
			}
		}
	}
}

func TestComponents(t *testing.T) {
	for seed := range uint64(20) {
		g := graph[int](seed, 80, 50, true)
		// The slow way: take the smaller label across every edge until none moves.
		want := make([]int, len(g))
		for i := range want {
			want[i] = i
		}
		for again := true; again; {
			again = false
			for _, v := range g {
				for _, e := range v.Edges {
					if want[v.ID] < want[e.To] {
						want[e.To], again = want[v.ID], true
					}
				}
			}
		}
		program, cfg := Components()
		got, _, err := Run(g, program, cfg)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(values(got), want) {
			t.Fatalf("seed %d: %v, want %v", seed, values(got), want)
		}
	}
}

func TestPageRank(t *testing.T) {
	g := graph[float64](1, 200, 600, false) // some vertices have no way out
	// Power iteration, to compare with.
	n := float64(len(g))
	want := slices.Repeat([]float64{1 / n}, len(g))
	for range 100 {
		next, lost := make([]float64, len(g)), 0.0
		for _, v := range g {
			if len(v.Edges) == 0 {
				lost += want[v.ID]
			}
			for _, e := range v.Edges {
				next[e.To] += want[v.ID] / float64(len(v.Edges))
			}
		}
		for i := range next {
			next[i] = 0.15/n + 0.85*(next[i]+lost/n)
		}
		want = next
	}
	program, cfg := PageRank(0.85, 1e-10)
	got, stats, err := Run(g, program, cfg)
	if err != nil {
		t.Fatal(err)
	}
	sum := 0.0
	for i, v := range got {
		sum += v.Value
		if math.Abs(v.Value-want[i]) > 1e-8 {
			t.Fatalf("vertex %d: %v, want %v", i, v.Value, want[i])
		}
	}
	if math.Abs(sum-1) > 1e-8 || stats.Delivered >= stats.Sent {
		t.Errorf("ranks add to %v; %d sent, %d delivered", sum, stats.Sent, stats.Delivered)
	}
}

// Losing workers must not change the answer, to the last bit.
func TestRecovery(t *testing.T) {
	g := graph[float64](2, 100, 300, false)
	program, cfg := PageRank(0.85, 1e-9)
	want, plain, err := Run(g, program, cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, every := range []int{1, 4, 1000} {
		lost := map[int]bool{}
		cfg.CheckpointEvery, cfg.Disk, cfg.Dir = every, disk.NewMem(), "/run"
		cfg.Lose = func(step int) (int, bool) {
			if (step == 3 || step == 10 || step == 11) && !lost[step] {
				lost[step] = true
				return step % 4, true
			}
			return 0, false
		}
		// A checkpoint that a crash cut short left part of itself.
		if err := cfg.Disk.MkdirAll(cfg.Dir); err != nil {
			t.Fatal(err)
		}
		half, err := cfg.Disk.CreateTemp(cfg.Dir, "worker-0.tmp-*")
		if err != nil {
			t.Fatal(err)
		}
		got, stats, err := Run(g, program, cfg)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := cfg.Disk.ReadFile(half.Name()); err == nil {
			t.Errorf("every %d: a half written checkpoint was left", every)
		}
		if !slices.Equal(values(got), values(want)) || stats.Recoveries != 3 {
			t.Fatalf("every %d: %d recoveries, answers differ: %v", every, stats.Recoveries, !slices.Equal(values(got), values(want)))
		}
		if every > 1 && stats.Supersteps <= plain.Supersteps {
			t.Errorf("every %d: %d supersteps, %d without loss: nothing was run again", every, stats.Supersteps, plain.Supersteps)
		}
	}
}

func TestErrors(t *testing.T) {
	g := graph[int](1, 5, 0, false)
	run := func(program Program[int, int], cfg Config[int]) error {
		_, _, err := Run(g, program, cfg)
		return err
	}
	halt := func(ctx *Context[int], _ *Vertex[int], _ []int) { ctx.VoteToHalt() }
	for name, err := range map[string]error{
		"bad config":    run(halt, Config[int]{Workers: -1}),
		"no directory":  run(halt, Config[int]{Disk: disk.NewMem(), CheckpointEvery: 1}),
		"never halts":   run(func(*Context[int], *Vertex[int], []int) {}, Config[int]{MaxSupersteps: 5}),
		"no such":       run(func(ctx *Context[int], _ *Vertex[int], _ []int) { ctx.Send(9, 1) }, Config[int]{}),
		"no aggregator": run(func(ctx *Context[int], _ *Vertex[int], _ []int) { ctx.Aggregate("x", 1) }, Config[int]{}),
		"no checkpoint": run(halt, Config[int]{Lose: func(int) (int, bool) { return 0, true }}),
	} {
		if err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	if _, _, err := Run([]Vertex[int]{{ID: 1}}, halt, Config[int]{}); err == nil {
		t.Error("misnumbered vertices were accepted")
	}
}

func TestTheGraphGivenIsNotChanged(t *testing.T) {
	g := []Vertex[int]{{ID: 0, Edges: []Edge{{To: 0, Weight: 1}}}}
	out, _, err := Run(g, func(ctx *Context[int], v *Vertex[int], _ []int) {
		v.Edges[0].Weight = 2
		ctx.VoteToHalt()
	}, Config[int]{})
	if err != nil {
		t.Fatal(err)
	}
	if g[0].Edges[0].Weight != 1 || out[0].Edges[0].Weight != 2 {
		t.Fatalf("given %v, got back %v", g[0].Edges, out[0].Edges)
	}
}
