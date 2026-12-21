package dataflow

// ANCHOR: linear

// Map applies f to every record. A change of the input becomes a change of the
// output by applying f to the change: nothing need be remembered.
func Map[T, U comparable](s *Stream[T], f func(T) U) *Stream[U] {
	return operator(s.g, func(out Z[U]) {
		s.g.took(len(s.delta))
		for x, n := range s.delta {
			out.Add(f(x), n)
		}
	})
}

// Filter keeps the records for which keep is true.
func Filter[T comparable](s *Stream[T], keep func(T) bool) *Stream[T] {
	return operator(s.g, func(out Z[T]) {
		s.g.took(len(s.delta))
		for x, n := range s.delta {
			if keep(x) {
				out.Add(x, n)
			}
		}
	})
}

// Concat is all the records of both, counts added.
func Concat[T comparable](a, b *Stream[T]) *Stream[T] {
	return operator(same(a.g, b.g), func(out Z[T]) {
		a.g.took(len(a.delta) + len(b.delta))
		out.Merge(a.delta, 1)
		out.Merge(b.delta, 1)
	})
}

// ANCHOR_END: linear

// Pair is a record under a key.
type Pair[K, V comparable] struct {
	Key   K
	Value V
}

// Both is a value from each side of a join.
type Both[A, B comparable] struct {
	Left  A
	Right B
}

// index is a collection of pairs, found by key.
type index[K, V comparable] map[K]Z[V]

func (ix index[K, V]) add(p Pair[K, V], n int) {
	z := ix[p.Key]
	if z == nil {
		z = Z[V]{}
		ix[p.Key] = z
	}
	z.Add(p.Value, n)
	if len(z) == 0 {
		delete(ix, p.Key)
	}
}

// ANCHOR: join

// Join pairs the records of a and b that have the same key. A change of one
// side is matched against all of the other. Matching the change of a against b
// as it was, and then the change of b against a as it is now, counts each new
// match exactly once.
func Join[K, A, B comparable](a *Stream[Pair[K, A]], b *Stream[Pair[K, B]]) *Stream[Pair[K, Both[A, B]]] {
	left, right := index[K, A]{}, index[K, B]{}
	return operator(same(a.g, b.g), func(out Z[Pair[K, Both[A, B]]]) {
		a.g.took(len(a.delta) + len(b.delta))
		for p, n := range a.delta {
			for v, m := range right[p.Key] {
				a.g.took(1)
				out.Add(Pair[K, Both[A, B]]{p.Key, Both[A, B]{p.Value, v}}, n*m)
			}
			left.add(p, n)
		}
		for p, n := range b.delta {
			for v, m := range left[p.Key] {
				a.g.took(1)
				out.Add(Pair[K, Both[A, B]]{p.Key, Both[A, B]{v, p.Value}}, m*n)
			}
			right.add(p, n)
		}
	})
}

// ANCHOR_END: join

// ANCHOR: reduce

// Reduce computes one result for each key from all the values under it, such
// as their sum or their maximum. Only the keys that changed are computed again:
// the old result is taken away and the new one added. A key with no values has
// no result. f must not keep or change what it is given.
func Reduce[K, V, R comparable](s *Stream[Pair[K, V]], f func(K, Z[V]) R) *Stream[Pair[K, R]] {
	held, results := index[K, V]{}, map[K]R{}
	return operator(s.g, func(out Z[Pair[K, R]]) {
		s.g.took(len(s.delta))
		touched := map[K]bool{}
		for p, n := range s.delta {
			held.add(p, n)
			touched[p.Key] = true
		}
		for k := range touched {
			if old, had := results[k]; had {
				out.Add(Pair[K, R]{k, old}, -1)
				delete(results, k)
			}
			if values, ok := held[k]; ok {
				s.g.took(len(values))
				results[k] = f(k, values)
				out.Add(Pair[K, R]{k, results[k]}, 1)
			}
		}
	})
}

// ANCHOR_END: reduce

// Distinct is each record with a positive count, once. It remembers the counts
// to tell when a record first appears and when its last copy goes.
func Distinct[T comparable](s *Stream[T]) *Stream[T] {
	counts := Z[T]{}
	return operator(s.g, func(out Z[T]) {
		s.g.took(len(s.delta))
		for x, n := range s.delta {
			was := counts[x] > 0
			counts.Add(x, n)
			switch is := counts[x] > 0; {
			case is && !was:
				out.Add(x, 1)
			case was && !is:
				out.Add(x, -1)
			}
		}
	})
}
