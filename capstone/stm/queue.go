package stm

// Queue is a bounded first-in first-out queue made of variables, so that it
// can be used inside a transaction beside other variables. Put waits while it
// is full and Take while it is empty, by Retry: each is a step that a larger
// transaction can include, or try with OrElse.
type Queue[T any] struct {
	slots      []*Var[T]
	head, tail *Var[int] // counters that only rise; an item's slot is its count modulo the capacity
}

// NewQueue makes a queue that holds at most capacity items.
func NewQueue[T any](capacity int) *Queue[T] {
	if capacity < 1 {
		panic("stm: a queue needs room for at least one item")
	}
	q := &Queue[T]{slots: make([]*Var[T], capacity), head: NewVar(0), tail: NewVar(0)}
	for i := range q.slots {
		q.slots[i] = NewVar(*new(T))
	}
	return q
}

// Put adds x at the back, and waits while the queue is full.
func (q *Queue[T]) Put(tx *Tx, x T) {
	h, t := q.head.Load(tx), q.tail.Load(tx)
	if t-h == len(q.slots) {
		Retry(tx)
	}
	q.slots[t%len(q.slots)].Store(tx, x)
	q.tail.Store(tx, t+1)
}

// Take removes the item at the front, and waits while the queue is empty.
func (q *Queue[T]) Take(tx *Tx) T {
	h, t := q.head.Load(tx), q.tail.Load(tx)
	if h == t {
		Retry(tx)
	}
	slot := q.slots[h%len(q.slots)]
	x := slot.Load(tx)
	slot.Store(tx, *new(T)) // let go of the item
	q.head.Store(tx, h+1)
	return x
}

// Len is how many items it holds.
func (q *Queue[T]) Len(tx *Tx) int { return q.tail.Load(tx) - q.head.Load(tx) }
