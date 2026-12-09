// Package unionfind tracks disjoint sets of the integers 0..n-1.
package unionfind

// Sets is a union-find structure with union by size and path halving.
type Sets struct{ parent, size []int }

// New returns n singleton sets.
func New(n int) *Sets {
	s := &Sets{make([]int, n), make([]int, n)}
	for i := range n {
		s.parent[i], s.size[i] = i, 1
	}
	return s
}

// Find returns the representative of i's set.
func (s *Sets) Find(i int) int {
	for s.parent[i] != i {
		s.parent[i] = s.parent[s.parent[i]]
		i = s.parent[i]
	}
	return i
}

// Union merges the sets holding a and b.
func (s *Sets) Union(a, b int) {
	a, b = s.Find(a), s.Find(b)
	if a == b {
		return
	}
	if s.size[a] < s.size[b] {
		a, b = b, a
	}
	s.parent[b] = a
	s.size[a] += s.size[b]
}
