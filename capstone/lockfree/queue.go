package lockfree

import "sync/atomic"

type queueNode[T any] struct {
	value T
	next  atomic.Pointer[queueNode[T]]
}

// Queue is the queue of Michael and Scott (1996): a list that always holds one
// node already read, so that adding at the tail and taking from the head touch
// different nodes. It must not be copied.
type Queue[T any] struct {
	head, tail atomic.Pointer[queueNode[T]]
	dom        Domain[queueNode[T]]
}

// QueueHandle is one goroutine's way into a queue.
type QueueHandle[T any] struct {
	q *Queue[T]
	*Handle[queueNode[T]]
}

// NewQueue returns an empty queue.
func NewQueue[T any]() *Queue[T] {
	q := &Queue[T]{}
	q.dom.name = "queue"
	dummy := new(queueNode[T])
	q.head.Store(dummy)
	q.tail.Store(dummy)
	return q
}

// Join returns a handle for one goroutine. Call Leave when it is done.
func (q *Queue[T]) Join() *QueueHandle[T] { return &QueueHandle[T]{q, q.dom.Join()} }

// ANCHOR: enqueue
// Enqueue adds v at the tail.
func (h *QueueHandle[T]) Enqueue(v T) {
	n := h.Get()
	n.value = v
	n.next.Store(nil)
	for {
		tail := h.Protect(0, &h.q.tail)
		next := tail.next.Load()
		if tail != h.q.tail.Load() {
			continue
		}
		if next != nil {
			// The tail is behind: whoever linked a node has not moved it yet.
			// Help, so that no goroutine's stall holds up the others.
			h.q.tail.CompareAndSwap(tail, next)
			continue
		}
		if tail.next.CompareAndSwap(nil, n) {
			h.q.tail.CompareAndSwap(tail, n)
			h.Clear(0)
			return
		}
		h.retries++
	}
}

// ANCHOR_END: enqueue

// ANCHOR: dequeue
// Dequeue removes the value at the head, or reports false if the queue is empty.
func (h *QueueHandle[T]) Dequeue() (v T, ok bool) {
	for {
		head := h.Protect(0, &h.q.head)
		tail := h.q.tail.Load()
		next := head.next.Load()
		h.Set(1, next)
		if head != h.q.head.Load() {
			continue // next may already have been freed
		}
		if next == nil {
			h.Clear(0)
			h.Clear(1)
			return v, false
		}
		if head == tail {
			h.q.tail.CompareAndSwap(tail, next)
			continue
		}
		v = next.value // before the swap: after it, next is the new head and may be retired
		if h.q.head.CompareAndSwap(head, next) {
			h.Clear(0)
			h.Clear(1)
			h.Retire(head)
			return v, true
		}
		h.retries++
	}
}

// ANCHOR_END: dequeue
