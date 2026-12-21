// Package lockfree holds data structures that many goroutines use at once with
// no lock: a stack, a queue and a sorted map. They change shared memory only
// with compare-and-swap, so a goroutine that stalls, or is stopped for good,
// never keeps the others from making progress.
//
// A garbage collector hides the hardest part of this. Where a language frees
// memory by hand, a thread that unlinks a node cannot free it, because another
// thread may be about to read it. And a node that is freed and then reused can
// fool a compare-and-swap that expects the old one (the ABA problem). Go's
// collector solves both for free, which is why the sorted map here needs
// nothing more. The stack and the queue recycle their own nodes, as C does,
// and protect them with hazard pointers (Michael, 2004).
package lockfree

import (
	"sync"
	"sync/atomic"
)

// hazards is how many nodes one goroutine may protect at once. The queue needs
// two, the stack one.
const hazards = 2

// Domain is the set of goroutines that share recycled nodes of one structure.
// The zero value is ready to use. It must not be copied.
type Domain[T any] struct {
	name      string
	handles   atomic.Pointer[Handle[T]] // every handle ever made: the list only grows
	count     atomic.Int64
	orphans   []*T // retired by a handle that left before it could free them
	orphaned  atomic.Int64
	mu        sync.Mutex // guards orphans, and only them
	unsafe    bool       // for tests: free at once, ignoring hazards
	threshold int        // for tests: retired nodes that make a scan; 0 chooses by handle count
}

// Handle is one goroutine's place in a domain: its hazard slots, the nodes it
// has retired and the nodes it may reuse. A handle belongs to one goroutine at
// a time.
type Handle[T any] struct {
	d       *Domain[T]
	hp      [hazards]atomic.Pointer[T]
	next    *Handle[T]
	busy    atomic.Bool
	retired []*T // unlinked, and maybe still read by another goroutine
	spare   []*T // unlinked and read by no one: free to reuse

	retries   float64 // flushed to the metrics when the handle leaves
	reclaimed float64
}

// Join returns a handle for the calling goroutine, reusing one that left.
func (d *Domain[T]) Join() *Handle[T] {
	for h := d.handles.Load(); h != nil; h = h.next {
		if h.busy.CompareAndSwap(false, true) {
			return h
		}
	}
	h := &Handle[T]{d: d}
	h.busy.Store(true)
	for {
		head := d.handles.Load()
		h.next = head
		if d.handles.CompareAndSwap(head, h) {
			break
		}
	}
	d.count.Add(1)
	return h
}

// Leave gives the handle up. What it retired and could not yet free goes to
// whoever scans next.
func (h *Handle[T]) Leave() {
	for i := range h.hp {
		h.hp[i].Store(nil)
	}
	h.scan()
	if len(h.retired) > 0 {
		h.d.mu.Lock()
		h.d.orphans = append(h.d.orphans, h.retired...)
		h.d.orphaned.Add(int64(len(h.retired)))
		h.d.mu.Unlock()
		clear(h.retired)
		h.retired = h.retired[:0]
	}
	// The metrics take a lock, so they are told once, here, and not on every retry.
	if h.d.name != "" {
		retries.Add(h.retries, h.d.name)
		reclaimed.Add(h.reclaimed, h.d.name)
	}
	h.retries, h.reclaimed = 0, 0
	h.busy.Store(false)
}

// Protect loads *src and announces that this goroutine is reading what it
// found. The load is repeated until it sees the same node after the
// announcement, which shows that the node was still linked when the announcement
// became visible: from then on no one frees it.
func (h *Handle[T]) Protect(slot int, src *atomic.Pointer[T]) *T {
	for {
		p := src.Load()
		h.hp[slot].Store(p)
		if src.Load() == p {
			return p
		}
	}
}

// Set announces a node the goroutine has already checked is still linked.
func (h *Handle[T]) Set(slot int, p *T) { h.hp[slot].Store(p) }

// Clear withdraws an announcement.
func (h *Handle[T]) Clear(slot int) { h.hp[slot].Store(nil) }

// Get returns a node to fill in: a recycled one if there is one, else a new one.
// It is not zeroed, so the caller must set every field.
func (h *Handle[T]) Get() *T {
	if len(h.spare) > 0 {
		p := h.spare[0]
		h.spare[0] = nil
		h.spare = h.spare[1:]
		return p
	}
	return new(T)
}

// Retire says that no one can reach p any more by following the structure. It
// becomes reusable once no goroutine has announced it.
func (h *Handle[T]) Retire(p *T) {
	if h.d.unsafe {
		h.spare = append(h.spare, p)
		return
	}
	h.retired = append(h.retired, p)
	limit := h.d.threshold
	if limit == 0 {
		// Scanning costs one pass over every hazard slot, so wait until at
		// least half of what has been retired is sure to be free.
		limit = max(8, 2*hazards*int(h.d.count.Load()))
	}
	if len(h.retired) >= limit {
		h.scan()
	}
}

// ANCHOR: scan
// scan frees what is retired and announced by no one. A node is announced
// before it can be retired and never again after, so reading the slots once,
// after the node was unlinked, is enough.
func (h *Handle[T]) scan() {
	d := h.d
	if d.orphaned.Load() > 0 {
		d.mu.Lock()
		h.retired = append(h.retired, d.orphans...)
		clear(d.orphans)
		d.orphans = d.orphans[:0]
		d.orphaned.Store(0)
		d.mu.Unlock()
	}
	announced := make(map[*T]struct{})
	for g := d.handles.Load(); g != nil; g = g.next {
		for i := range g.hp {
			if p := g.hp[i].Load(); p != nil {
				announced[p] = struct{}{}
			}
		}
	}
	kept := h.retired[:0]
	for _, p := range h.retired {
		if _, held := announced[p]; held {
			kept = append(kept, p)
		} else {
			h.spare = append(h.spare, p)
			h.reclaimed++
		}
	}
	clear(h.retired[len(kept):])
	h.retired = kept
}

// ANCHOR_END: scan
