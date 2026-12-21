package dataflow

// ANCHOR: iterate

// round is one pass through the body of a loop: x goes in, and what comes out,
// with the seed, is the x of the next.
type round[T, S comparable] struct {
	g       *Graph
	x, seed *Source[T]
	side    *Source[S]
	next    *Stream[T]
}

// Iterate is the smallest set that holds the seed and is closed under body:
// x = distinct(seed + body(x, side)). The body is built from the operators of
// this package, reading only x and side: anything else it needs from outside
// comes in as side. It must only ever add records when given more, and have a
// finite result, or Step does not return.
func Iterate[T, S comparable](seed *Stream[T], side *Stream[S], body func(x *Stream[T], side *Stream[S]) *Stream[T]) *Stream[T] {
	g := same(seed.g, side.g)
	var rounds []*round[T, S]
	seeds, sides := Z[T]{}, Z[S]{} // all so far, to give to a new round
	result := Z[T]{}               // what comes out of the last round
	diff := Z[T]{}                 // that, less what goes into the last round

	// add makes a round, gives it everything there is, and runs it.
	add := func() *round[T, S] {
		r := &round[T, S]{g: &Graph{top: g.top}}
		r.x, r.seed, r.side = Input[T](r.g), Input[T](r.g), Input[S](r.g)
		r.next = Distinct(Concat(r.seed.Stream, body(r.x.Stream, r.side.Stream)))
		r.x.pending.Merge(result, 1)
		r.seed.pending.Merge(seeds, 1)
		r.side.pending.Merge(sides, 1)
		r.g.step()
		return r
	}
	return operator(g, func(out Z[T]) {
		seeds.Merge(seed.delta, 1)
		sides.Merge(side.delta, 1)
		// Carry the change through the rounds there are: each round's change
		// of output is the next one's change of input.
		in, next := Z[T]{}, Z[T]{}
		for _, r := range rounds {
			in = next
			r.x.pending.Merge(in, 1)
			r.seed.pending.Merge(seed.delta, 1)
			r.side.pending.Merge(side.delta, 1)
			r.g.step()
			next = r.next.delta
		}
		out.Merge(next, 1)
		result.Merge(next, 1)
		diff.Merge(next, 1)
		diff.Merge(in, -1)
		// Add rounds until one gives out what it took in.
		for len(rounds) == 0 && len(seeds)+len(sides) > 0 || len(diff) > 0 {
			r := add()
			rounds = append(rounds, r)
			diff = Z[T]{}
			diff.Merge(r.next.delta, 1) // all it gave out, being new
			diff.Merge(result, -1)
			out.Merge(diff, 1)
			result.Merge(diff, 1)
		}
	})
}

// ANCHOR_END: iterate
