package dataflow

// Graph is some operators, run in the order they were made, which is an order
// in which each comes after those it reads from.
type Graph struct {
	run  []func()
	work int // records taken in, over all steps
	top  *Graph
}

// New returns an empty graph.
func New() *Graph {
	g := &Graph{}
	g.top = g
	return g
}

// Stream is the changes that come out of an operator, one for each step.
type Stream[T comparable] struct {
	g     *Graph
	delta Z[T] // of the current step
}

func stream[T comparable](g *Graph) *Stream[T] { return &Stream[T]{g: g, delta: Z[T]{}} }

// operator adds to a graph a stream whose change is computed by f.
func operator[T comparable](g *Graph, f func(out Z[T])) *Stream[T] {
	s := stream[T](g)
	g.run = append(g.run, func() {
		s.delta = Z[T]{}
		f(s.delta)
	})
	return s
}

// same checks that two streams an operator reads belong to one graph. A loop
// body that reads a stream from outside would miss its past.
func same(a, b *Graph) *Graph {
	if a != b {
		panic("dataflow: streams of different graphs, or a loop body reading from outside")
	}
	return a
}

func (g *Graph) took(n int) { g.top.work += n }

func (g *Graph) step() {
	for _, f := range g.run {
		f()
	}
}

// Step carries the changes made to the inputs through every operator.
func (g *Graph) Step() {
	before := g.work
	g.step()
	steps.Inc()
	worked.Add(float64(g.work - before))
}

// Work is the number of records that operators have taken in so far: a measure
// of cost that does not depend on the machine.
func (g *Graph) Work() int { return g.work }

// Source is where changes enter a graph.
type Source[T comparable] struct {
	Stream  *Stream[T]
	pending Z[T]
}

// Input adds a source to a graph.
func Input[T comparable](g *Graph) *Source[T] {
	src := &Source[T]{pending: Z[T]{}}
	src.Stream = operator(g, func(out Z[T]) {
		out.Merge(src.pending, 1)
		src.pending = Z[T]{}
	})
	return src
}

// Change adds n to the count of x at the next step.
func (s *Source[T]) Change(x T, n int) { s.pending.Add(x, n) }

// Insert adds x at the next step.
func (s *Source[T]) Insert(x T) { s.Change(x, 1) }

// Delete takes one x away at the next step.
func (s *Source[T]) Delete(x T) { s.Change(x, -1) }

// View is a collection as it is after the last step.
type View[T comparable] struct {
	now  Z[T]
	last *Stream[T]
}

// Output keeps a stream's changes added up.
func Output[T comparable](s *Stream[T]) *View[T] {
	v := &View[T]{now: Z[T]{}, last: s}
	s.g.run = append(s.g.run, func() { v.now.Merge(s.delta, 1) })
	return v
}

// All is the collection. It must not be changed.
func (v *View[T]) All() Z[T] { return v.now }

// Changed is what the last step did to it. It must not be changed.
func (v *View[T]) Changed() Z[T] { return v.last.delta }
