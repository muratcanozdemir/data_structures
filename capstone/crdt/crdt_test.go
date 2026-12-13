package crdt

import (
	"maps"
	"math/rand/v2"
	"testing"
)

// Replicas that merge in any order, any number of times, end up agreeing on the
// sum of every change.
func TestReplicasConverge(t *testing.T) {
	nodes := []string{"a", "b", "c"}
	for seed := range uint64(50) {
		rng := rand.New(rand.NewPCG(seed, 1))
		replicas := []PNCounter{NewPNCounter(), NewPNCounter(), NewPNCounter()}
		var want int64
		for range 200 {
			i := rng.IntN(len(replicas))
			if rng.IntN(3) == 0 {
				replicas[i].Merge(replicas[rng.IntN(len(replicas))])
				continue
			}
			delta := int64(rng.IntN(21) - 10)
			replicas[i].Add(nodes[i], delta)
			want += delta
		}
		for _, to := range rng.Perm(len(replicas)) {
			for _, from := range rng.Perm(len(replicas)) {
				replicas[to].Merge(replicas[from])
			}
		}
		for _, to := range replicas {
			for _, from := range replicas {
				to.Merge(from)
			}
		}
		for i, r := range replicas {
			if r.Value() != want {
				t.Fatalf("seed %d: replica %d has %d, want %d", seed, i, r.Value(), want)
			}
		}
	}
}

func TestMergeTakesTheLargerOfEachSlot(t *testing.T) {
	g, other := GCounter{"a": 5, "b": 1}, GCounter{"a": 3, "c": 2}
	for range 2 {
		g.Merge(other)
	}
	if want := (GCounter{"a": 5, "b": 1, "c": 2}); !maps.Equal(g, want) || g.Value() != 8 {
		t.Errorf("%v", g)
	}
	if !maps.Equal(other, GCounter{"a": 3, "c": 2}) {
		t.Errorf("merging changed the source: %v", other)
	}
}
