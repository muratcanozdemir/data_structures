package search

import "math"

const damping = 0.85

// pageRank returns, for each page, the share of time a surfer spends on it who
// follows a random link with probability 0.85 and otherwise jumps anywhere.
// links[i] lists the distinct pages that i links to.
func pageRank(links [][]int) []float64 {
	n := len(links)
	rank, next := make([]float64, n), make([]float64, n)
	for i := range rank {
		rank[i] = 1 / float64(n)
	}
	// ANCHOR: pagerank
	for range 100 {
		dangling := 0.0 // rank held by pages with nowhere to go
		for i, out := range links {
			if len(out) == 0 {
				dangling += rank[i]
			}
		}
		for i := range next {
			next[i] = (1 - damping + damping*dangling) / float64(n)
		}
		for i, out := range links {
			for _, j := range out {
				next[j] += damping * rank[i] / float64(len(out))
			}
		}
		change := 0.0
		for i := range next {
			change += math.Abs(next[i] - rank[i])
		}
		rank, next = next, rank
		if change < 1e-10 {
			break
		}
	}
	// ANCHOR_END: pagerank
	return rank
}
