package pregel

import "math"

// ANCHOR: pagerank

// PageRank is each vertex's share of the time a surfer spends on it, who
// follows an edge with probability damping and otherwise jumps anywhere. It
// stops when the ranks move by less than tolerance in all.
func PageRank(damping, tolerance float64) (Program[float64, float64], Config[float64]) {
	program := func(ctx *Context[float64], v *Vertex[float64], msgs []float64) {
		n := float64(ctx.Vertices())
		if ctx.Superstep() == 0 {
			v.Value = 1 / n
		} else {
			in := 0.0
			for _, m := range msgs {
				in += m
			}
			// What sits on vertices with no way out is shared by all.
			lost, _ := ctx.Aggregated("lost")
			rank := (1-damping)/n + damping*(in+lost/n)
			ctx.Aggregate("moved", math.Abs(rank-v.Value))
			v.Value = rank
		}
		if moved, ok := ctx.Aggregated("moved"); ok && moved < tolerance {
			ctx.VoteToHalt()
			return
		}
		if len(v.Edges) == 0 {
			ctx.Aggregate("lost", v.Value)
			return
		}
		ctx.SendToNeighbors(v.Value / float64(len(v.Edges)))
	}
	add := func(a, b float64) float64 { return a + b }
	return program, Config[float64]{Combine: add, Aggregators: map[string]func(a, b float64) float64{"lost": add, "moved": add}}
}

// ANCHOR_END: pagerank

// ANCHOR: shortest

// ShortestPaths leaves in each vertex the length of the shortest path to it
// from source, or infinity. Weights must not be negative.
func ShortestPaths(source int) (Program[float64, float64], Config[float64]) {
	program := func(ctx *Context[float64], v *Vertex[float64], msgs []float64) {
		if ctx.Superstep() == 0 {
			v.Value = math.Inf(1)
		}
		best := math.Inf(1)
		if ctx.Superstep() == 0 && v.ID == source {
			best = 0
		}
		for _, m := range msgs {
			best = min(best, m)
		}
		if best < v.Value {
			v.Value = best
			for _, e := range v.Edges {
				ctx.Send(e.To, best+e.Weight)
			}
		}
		ctx.VoteToHalt()
	}
	return program, Config[float64]{Combine: func(a, b float64) float64 { return min(a, b) }}
}

// ANCHOR_END: shortest

// Components leaves in each vertex the smallest number of any vertex connected
// to it. Every edge must be there in both directions.
func Components() (Program[int, int], Config[int]) {
	program := func(ctx *Context[int], v *Vertex[int], msgs []int) {
		best := v.Value
		if ctx.Superstep() == 0 {
			best = v.ID
		}
		for _, m := range msgs {
			best = min(best, m)
		}
		if ctx.Superstep() == 0 || best < v.Value {
			v.Value = best
			ctx.SendToNeighbors(best)
		}
		ctx.VoteToHalt()
	}
	return program, Config[int]{Combine: func(a, b int) int { return min(a, b) }}
}
