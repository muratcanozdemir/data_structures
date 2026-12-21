package dataflow

// Z is a set in which each record has a count: a collection, or a change to
// one. A record with count zero is not held.
type Z[T comparable] map[T]int

// Add changes the count of x by n.
func (z Z[T]) Add(x T, n int) {
	if n == 0 {
		return
	}
	if z[x] += n; z[x] == 0 {
		delete(z, x)
	}
}

// Merge adds another change, sign times.
func (z Z[T]) Merge(other Z[T], sign int) {
	for x, n := range other {
		z.Add(x, sign*n)
	}
}
