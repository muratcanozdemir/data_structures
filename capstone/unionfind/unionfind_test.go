package unionfind

import (
	"math/rand/v2"
	"testing"
)

// Compare with the slow way: give every member of one set the other's label.
func TestAgainstRelabelling(t *testing.T) {
	const n = 200
	rng := rand.New(rand.NewPCG(1, 2))
	s := New(n)
	label := make([]int, n)
	for i := range label {
		label[i] = i
	}
	for range 300 {
		a, b := rng.IntN(n), rng.IntN(n)
		s.Union(a, b)
		for i, old := 0, label[b]; i < n; i++ {
			if label[i] == old {
				label[i] = label[a]
			}
		}
		for i := range n {
			j := rng.IntN(n)
			if (s.Find(i) == s.Find(j)) != (label[i] == label[j]) {
				t.Fatalf("%d and %d: together is %v", i, j, label[i] == label[j])
			}
		}
	}
}
