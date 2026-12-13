package heap

import (
	"math/rand/v2"
	"slices"
	"testing"
)

// Pushes and pops in any mixture must agree with a sorted slice.
func TestAgainstSortedSlice(t *testing.T) {
	for _, less := range []func(a, b int) bool{
		func(a, b int) bool { return a < b },
		func(a, b int) bool { return a > b },
	} {
		rng := rand.New(rand.NewPCG(1, 2))
		h := New(less)
		var want []int
		for range 5000 {
			if rng.IntN(5) < 3 {
				item := rng.IntN(100) // small, so that there are ties
				h.Push(item)
				i, _ := slices.BinarySearchFunc(want, item, func(a, b int) int {
					switch {
					case less(a, b):
						return -1
					case less(b, a):
						return 1
					}
					return 0
				})
				want = slices.Insert(want, i, item)
			} else {
				got, ok := h.Pop()
				if ok != (len(want) > 0) || ok && got != want[0] {
					t.Fatalf("popped %d, %v", got, ok)
				}
				if ok {
					want = want[1:]
				}
			}
			if h.Len() != len(want) {
				t.Fatalf("length %d, want %d", h.Len(), len(want))
			}
		}
	}
}
