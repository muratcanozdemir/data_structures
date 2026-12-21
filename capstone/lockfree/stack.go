package lockfree

import "sync/atomic"

type stackNode[T any] struct {
	value T
	next  atomic.Pointer[stackNode[T]]
}

// Stack is Treiber's stack (1986): a list with one pointer to its top, changed
// by swapping that pointer. It must not be copied.
type Stack[T any] struct {
	top   atomic.Pointer[stackNode[T]]
	dom   Domain[stackNode[T]]
	pause func() // for tests: runs in Pop between reading the top and swapping it
}

// StackHandle is one goroutine's way into a stack.
type StackHandle[T any] struct {
	s *Stack[T]
	*Handle[stackNode[T]]
}

// NewStack returns an empty stack.
func NewStack[T any]() *Stack[T] {
	s := &Stack[T]{}
	s.dom.name = "stack"
	return s
}

// Join returns a handle for one goroutine. Call Leave when it is done.
func (s *Stack[T]) Join() *StackHandle[T] { return &StackHandle[T]{s, s.dom.Join()} }

// Push puts v on top.
func (h *StackHandle[T]) Push(v T) {
	n := h.Get()
	n.value = v
	for {
		top := h.s.top.Load()
		n.next.Store(top)
		if h.s.top.CompareAndSwap(top, n) {
			return
		}
		h.retries++
	}
}

// ANCHOR: pop
// Pop takes the top value, or reports false if the stack is empty.
func (h *StackHandle[T]) Pop() (v T, ok bool) {
	for {
		// Without the announcement, another goroutine could pop this node,
		// push it again and so make the swap below succeed with a stale next.
		top := h.Protect(0, &h.s.top)
		if top == nil {
			return v, false
		}
		next := top.next.Load()
		if h.s.pause != nil {
			h.s.pause()
		}
		if h.s.top.CompareAndSwap(top, next) {
			v = top.value
			h.Clear(0)
			h.Retire(top)
			return v, true
		}
		h.retries++
	}
}

// ANCHOR_END: pop
