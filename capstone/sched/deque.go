package sched

import "sync/atomic"

// ring is the array a Deque keeps its items in: a power of two long, indexed
// from below by the deque's own ever-growing positions.
type ring[T any] struct {
	mask  int64
	slots []atomic.Pointer[T]
}

func newRing[T any](size int64) *ring[T] {
	return &ring[T]{mask: size - 1, slots: make([]atomic.Pointer[T], size)}
}

func (r *ring[T]) get(i int64) *T    { return r.slots[i&r.mask].Load() }
func (r *ring[T]) put(i int64, p *T) { r.slots[i&r.mask].Store(p) }

// grow returns a ring twice as long with the items from top to bottom in it.
// The old ring stays as it was, for a thief that is still reading it.
func (r *ring[T]) grow(top, bottom int64) *ring[T] {
	n := newRing[T](2 * int64(len(r.slots)))
	for i := top; i < bottom; i++ {
		n.put(i, r.get(i))
	}
	return n
}

// Result says what a steal found.
type Result int

const (
	// Empty means the deque had nothing to take.
	Empty Result = iota
	// Abort means another thief, or the owner, took the item first. The deque
	// may still hold more: try again, or another deque.
	Abort
	// Stolen means the item came back.
	Stolen
)

// Deque is the work-stealing deque of Chase and Lev (2005), in the form that
// Lê and others (2013) proved correct. One goroutine, the owner, pushes and
// pops at the bottom; any number of others steal from the top. The owner's
// two operations are plain loads and stores unless the deque is nearly empty,
// so a worker that has work pays almost nothing for its being stealable.
//
// Items are pointers, because a thief reads a slot that the owner may be
// writing again, and only an atomic pointer can be read like that. A Deque must
// not be copied.
type Deque[T any] struct {
	top    atomic.Int64 // the next item to steal; only ever rises
	bottom atomic.Int64 // one past the item the owner pushed last
	buf    atomic.Pointer[ring[T]]

	// For tests. pause runs in Steal after the item is read and before it is
	// claimed; plain makes Pop skip the claim on the last item.
	pause func()
	plain bool
}

// NewDeque returns an empty deque. It starts with room for 1<<logSize items
// and doubles when full.
func NewDeque[T any](logSize uint) *Deque[T] {
	d := &Deque[T]{}
	d.buf.Store(newRing[T](1 << logSize))
	return d
}

// Len is the number of items, if no one else is using the deque.
func (d *Deque[T]) Len() int { return int(max(0, d.bottom.Load()-d.top.Load())) }

// Push adds p at the bottom. Only the owner may call it.
func (d *Deque[T]) Push(p *T) {
	b, t := d.bottom.Load(), d.top.Load()
	r := d.buf.Load()
	if b-t > r.mask {
		r = r.grow(t, b)
		d.buf.Store(r)
	}
	r.put(b, p)
	d.bottom.Store(b + 1) // the item is visible to thieves only from here
}

// ANCHOR: pop

// Pop takes the item pushed last, or nil if the deque is empty. Only the
// owner may call it.
func (d *Deque[T]) Pop() *T {
	b := d.bottom.Load() - 1
	r := d.buf.Load()
	// Announce the take before reading top. Go's atomics are all ordered, so a
	// thief that reads bottom after this store sees the smaller deque, and one
	// that read it before has already moved top, which the read below sees.
	d.bottom.Store(b)
	t := d.top.Load()
	if t > b { // it was empty
		d.bottom.Store(b + 1)
		return nil
	}
	p := r.get(b)
	if t < b { // two or more items: no thief can reach this one
		return p
	}
	// The last item, which a thief may be taking at this moment. Whoever moves
	// top from t to t+1 owns it.
	if !d.plain && !d.top.CompareAndSwap(t, t+1) {
		p = nil
	}
	d.bottom.Store(b + 1)
	return p
}

// ANCHOR_END: pop

// ANCHOR: steal

// Steal takes the item pushed first. Any goroutine may call it.
func (d *Deque[T]) Steal() (*T, Result) {
	t := d.top.Load()
	b := d.bottom.Load()
	if t >= b {
		return nil, Empty
	}
	p := d.buf.Load().get(t)
	if d.pause != nil {
		d.pause()
	}
	// If the owner has since popped this item, or another thief has stolen it,
	// top has moved and the swap fails. If the owner pushed so far that the slot
	// was written again, top must have moved too, for the deque is never fuller
	// than its ring.
	if !d.top.CompareAndSwap(t, t+1) {
		return nil, Abort
	}
	return p, Stolen
}

// ANCHOR_END: steal
