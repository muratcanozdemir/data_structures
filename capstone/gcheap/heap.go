// Package gcheap is a toy memory manager: a slab allocator over a flat array
// of words, and a mark-sweep collector that finds live objects precisely.
//
// The arena is cut into pages of 512 words. A page is free, a slab of
// same-sized slots (one size class per slab), or part of a run of pages that
// holds one large object. Every object starts with a header word, followed by
// its slots. A slot holds either an integer (low bit set) or a pointer (low
// bit clear, the address shifted left by one; zero is nil), so the collector
// never has to guess which words are pointers.
package gcheap

import (
	"errors"
	"fmt"
)

// PageWords is the size of a page, in words.
const PageWords = 512

// Addr is the word index of an object's header. Zero is never an object.
type Addr uint64

var (
	// ErrOutOfMemory means no run of free pages is large enough, even after a collection.
	ErrOutOfMemory = errors.New("gcheap: out of memory")
	// ErrBadAddr means an address is not the start of a live object.
	ErrBadAddr = errors.New("gcheap: not a live object")
	// ErrCorrupt means the heap broke one of its own invariants.
	ErrCorrupt = errors.New("gcheap: heap is corrupt")
)

// Word values.
func Int(v int64) uint64   { return uint64(v)<<1 | 1 }
func Ptr(a Addr) uint64    { return uint64(a) << 1 }
func IsPtr(w uint64) bool  { return w&1 == 0 }
func AsInt(w uint64) int64 { return int64(w) >> 1 }
func AsAddr(w uint64) Addr { return Addr(w >> 1) }

const (
	allocated = 1 << 0
	marked    = 1 << 1
	lenShift  = 8
	poison    = 0xDEADBEEFDEADBEE0 // fills freed slots; an even word, so never read as an integer
)

func header(slots int) uint64 { return uint64(slots)<<lenShift | allocated }

// Small objects (header included) round up to one of these sizes, in words.
var classes = []int{2, 4, 8, 16, 32, 64, 128, 256}

type kind uint8

const (
	free kind = iota
	slab
	largeHead
	largeTail
)

type page struct {
	kind  kind
	class int  // slab: index into classes
	run   int  // largeHead: pages in the run
	head  Addr // slab: first free slot, or 0
	nfree int  // slab: free slots
}

// A Heap is not safe for concurrent use.
type Heap struct {
	words   []uint64
	pages   []page
	partial [][]int // slabs with a free slot, by class
	roots   map[int]Addr
	nextID  int

	// AutoCollect makes an allocation that cannot be met collect once and retry.
	// Anything not reachable from a root can then vanish during any Alloc.
	AutoCollect bool

	Collections int
}

// New makes a heap of the given number of pages. Page 0 is never used, so
// that address zero can mean nil.
func New(pages int) *Heap {
	h := &Heap{
		words:       make([]uint64, (pages+1)*PageWords),
		pages:       make([]page, pages+1),
		partial:     make([][]int, len(classes)),
		roots:       map[int]Addr{},
		AutoCollect: true,
	}
	h.pages[0].kind = largeTail // reserved
	return h
}

func classFor(total int) int {
	for i, c := range classes {
		if total <= c {
			return i
		}
	}
	return -1
}

// Alloc makes an object with the given number of slots, all nil.
func (h *Heap) Alloc(slots int) (Addr, error) {
	if slots < 0 || slots >= 1<<40 {
		return 0, fmt.Errorf("gcheap: bad size %d", slots)
	}
	a, ok := h.tryAlloc(slots)
	if !ok && h.AutoCollect {
		if _, err := h.Collect(); err != nil {
			return 0, err
		}
		a, ok = h.tryAlloc(slots)
	}
	if !ok {
		return 0, ErrOutOfMemory
	}
	return a, nil
}

func (h *Heap) tryAlloc(slots int) (Addr, bool) {
	total := slots + 1
	c := classFor(total)
	if c < 0 {
		return h.allocLarge(slots)
	}
	for len(h.partial[c]) > 0 {
		p := h.partial[c][len(h.partial[c])-1]
		if h.pages[p].nfree == 0 {
			h.partial[c] = h.partial[c][:len(h.partial[c])-1]
			continue
		}
		return h.take(p, slots), true
	}
	p := h.findRun(1)
	if p < 0 {
		return 0, false
	}
	h.makeSlab(p, c)
	h.partial[c] = append(h.partial[c], p)
	return h.take(p, slots), true
}

// makeSlab cuts a free page into slots of one class, chained as a free list.
func (h *Heap) makeSlab(p, c int) {
	size := classes[c]
	n := PageWords / size
	h.pages[p] = page{kind: slab, class: c, nfree: n}
	base := Addr(p * PageWords)
	for i := n - 1; i >= 0; i-- {
		h.freeSlot(p, base+Addr(i*size))
	}
}

// freeSlot poisons a slot and puts it on its slab's free list.
func (h *Heap) freeSlot(p int, a Addr) {
	size := classes[h.pages[p].class]
	h.words[a] = 0
	h.words[a+1] = uint64(h.pages[p].head)
	for i := 2; i < size; i++ {
		h.words[int(a)+i] = poison
	}
	h.pages[p].head = a
}

// take pops a slot from a slab with room and initialises it.
func (h *Heap) take(p, slots int) Addr {
	pg := &h.pages[p]
	a := pg.head
	pg.head = Addr(h.words[a+1])
	pg.nfree--
	h.words[a] = header(slots)
	for i := 1; i <= slots; i++ {
		h.words[int(a)+i] = 0
	}
	// Words past the object's end stay poisoned.
	return a
}

// findRun returns the first page of the first run of n free pages, or -1.
func (h *Heap) findRun(n int) int {
	run := 0
	for p := 1; p < len(h.pages); p++ {
		if h.pages[p].kind != free {
			run = 0
			continue
		}
		if run++; run == n {
			return p - n + 1
		}
	}
	return -1
}

func (h *Heap) allocLarge(slots int) (Addr, bool) {
	n := (slots + 1 + PageWords - 1) / PageWords
	p := h.findRun(n)
	if p < 0 {
		return 0, false
	}
	h.pages[p] = page{kind: largeHead, run: n}
	for i := 1; i < n; i++ {
		h.pages[p+i] = page{kind: largeTail}
	}
	a := Addr(p * PageWords)
	h.words[a] = header(slots)
	clear(h.words[int(a)+1 : int(a)+1+slots])
	return a, true
}

// object returns the page of a live object, or an error.
func (h *Heap) object(a Addr) (int, error) {
	p := int(a / PageWords)
	if a == 0 || p >= len(h.pages) {
		return 0, ErrBadAddr
	}
	switch h.pages[p].kind {
	case slab:
		size := classes[h.pages[p].class]
		if int(a)%PageWords%size != 0 || int(a)%PageWords+size > PageWords || h.words[a]&allocated == 0 {
			return 0, ErrBadAddr
		}
	case largeHead:
		if int(a)%PageWords != 0 || h.words[a]&allocated == 0 {
			return 0, ErrBadAddr
		}
	default:
		return 0, ErrBadAddr
	}
	return p, nil
}

// Len returns the number of slots of a live object.
func (h *Heap) Len(a Addr) (int, error) {
	if _, err := h.object(a); err != nil {
		return 0, fmt.Errorf("%w: %d", err, a)
	}
	return int(h.words[a] >> lenShift), nil
}

// Load reads slot i of an object.
func (h *Heap) Load(a Addr, i int) (uint64, error) {
	n, err := h.Len(a)
	if err != nil || i < 0 || i >= n {
		return 0, cmpErr(err, a, i, n)
	}
	return h.words[int(a)+1+i], nil
}

// Store writes slot i of an object. A pointer must name a live object or be nil.
func (h *Heap) Store(a Addr, i int, w uint64) error {
	n, err := h.Len(a)
	if err != nil || i < 0 || i >= n {
		return cmpErr(err, a, i, n)
	}
	if IsPtr(w) && w != 0 {
		if _, err := h.object(AsAddr(w)); err != nil {
			return fmt.Errorf("%w: storing pointer %d", err, AsAddr(w))
		}
	}
	h.words[int(a)+1+i] = w
	return nil
}

func cmpErr(err error, a Addr, i, n int) error {
	if err != nil {
		return err
	}
	return fmt.Errorf("gcheap: slot %d of %d in object %d", i, n, a)
}

// Free releases an object by hand. Freeing it twice is an error.
func (h *Heap) Free(a Addr) error {
	p, err := h.object(a)
	if err != nil {
		return fmt.Errorf("%w: %d", err, a)
	}
	h.release(p, a)
	return nil
}

func (h *Heap) release(p int, a Addr) {
	pg := &h.pages[p]
	if pg.kind == largeHead {
		n := pg.run
		for i := 0; i < n; i++ {
			h.pages[p+i] = page{}
		}
		clear(h.words[p*PageWords : (p+n)*PageWords])
		return
	}
	wasFull := pg.nfree == 0
	h.freeSlot(p, a)
	pg.nfree++
	if size := classes[pg.class]; pg.nfree == PageWords/size {
		h.dropSlab(p) // every slot is free: give the page back
		return
	}
	if wasFull {
		h.partial[pg.class] = append(h.partial[pg.class], p)
	}
}

func (h *Heap) dropSlab(p int) {
	c := h.pages[p].class
	h.partial[c] = deleteValue(h.partial[c], p)
	h.pages[p] = page{}
	clear(h.words[p*PageWords : (p+1)*PageWords])
}

func deleteValue(s []int, v int) []int {
	for i, x := range s {
		if x == v {
			return append(s[:i], s[i+1:]...)
		}
	}
	return s
}

// Roots. The collector keeps whatever is reachable from these.

// AddRoot registers an object and returns a handle for it.
func (h *Heap) AddRoot(a Addr) int {
	h.nextID++
	h.roots[h.nextID] = a
	return h.nextID
}

// SetRoot points a handle at another object, or at nil.
func (h *Heap) SetRoot(id int, a Addr) { h.roots[id] = a }

// DropRoot forgets a handle.
func (h *Heap) DropRoot(id int) { delete(h.roots, id) }

// Root returns what a handle points at.
func (h *Heap) Root(id int) Addr { return h.roots[id] }

// Objects returns the address of every live object, ascending.
func (h *Heap) Objects() []Addr {
	var out []Addr
	h.each(func(_ int, a Addr) { out = append(out, a) })
	return out
}

// each visits every allocated object, in address order.
func (h *Heap) each(f func(p int, a Addr)) {
	for p := 1; p < len(h.pages); p++ {
		switch h.pages[p].kind {
		case slab:
			size := classes[h.pages[p].class]
			for off := 0; off+size <= PageWords; off += size {
				if a := Addr(p*PageWords + off); h.words[a]&allocated != 0 {
					f(p, a)
				}
			}
		case largeHead:
			f(p, Addr(p*PageWords))
		}
	}
}

// Usage is how the heap's pages are spent.
type Usage struct {
	Pages, FreePages int
	Objects          int
	LiveWords        int // headers and slots of live objects
	SlabWords        int // words in slab pages and large runs
}

// Usage counts pages and objects.
func (h *Heap) Usage() Usage {
	u := Usage{Pages: len(h.pages) - 1}
	for p := 1; p < len(h.pages); p++ {
		switch h.pages[p].kind {
		case free:
			u.FreePages++
		default:
			u.SlabWords += PageWords
		}
	}
	h.each(func(_ int, a Addr) {
		u.Objects++
		u.LiveWords += 1 + int(h.words[a]>>lenShift)
	})
	return u
}
