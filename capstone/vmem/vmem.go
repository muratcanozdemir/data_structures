// Package vmem simulates virtual memory: address spaces whose pages are
// mapped by a three-level page table, a cache of xlat that sits in
// front of it, a small physical memory shared by all spaces, and swap behind
// it, with a choice of policy for which page to push out, pages shared
// copy-on-write after a fork, and counts of what each of these costs.
package vmem

import (
	"errors"
	"fmt"
	"sort"
	"sync"
)

// The shape of an address, as in RISC-V's Sv39: 12 bits within a 4 KiB page,
// and three levels of 9 bits to find the page.
const (
	PageBits  = 12
	PageSize  = 1 << PageBits
	levelBits = 9
	levels    = 3
	AddrBits  = PageBits + levels*levelBits
	MaxAddr   = uint64(1) << AddrBits // the first address that does not exist
	maxPage   = MaxAddr >> PageBits
)

var (
	ErrSegv    = errors.New("vmem: address is not mapped")
	ErrProt    = errors.New("vmem: write to a read-only page")
	ErrRange   = errors.New("vmem: address beyond the end of the address space")
	ErrOverlap = errors.New("vmem: range is already mapped")
	ErrClosed  = errors.New("vmem: address space is closed")
)

// Config is the shape of a machine.
type Config struct {
	Frames  int    // frames of physical memory, at least 2
	Policy  string // which page to push out: "fifo", "lru" or "clock" (the default)
	TLBSets int    // sets in the TLB (default 16)
	TLBWays int    // entries in a set (default 4)
	// FlushOnSwitch empties the TLB whenever an access comes from another
	// address space than the last one, as hardware without address space
	// numbers must.
	FlushOnSwitch bool
}

// Stats counts what has happened. They are counts of events and not times,
// so that they mean the same on a busy machine.
type Stats struct {
	Accesses, TLBHits, TLBMisses int
	WalkReads                    int // page-table entries read by walks
	DirtyUpdates                 int // first writes through a cached read-only-so-far translation
	Flushes                      int // whole-TLB flushes on a change of address space
	ZeroFills, SwapIns           int // faults that made a new page, and that read one back
	CowCopies, CowReuses         int // writes to a shared page that copied it, and that found it no longer shared
	Evictions                    int // pages pushed out for lack of a frame
	SwapOuts, CleanDrops         int // evicted pages written to swap, and ones that swap already held
}

// Faults is the faults that made a page appear: those of a zero fill, a swap
// in and a copy on write.
func (s Stats) Faults() int { return s.ZeroFills + s.SwapIns + s.CowCopies + s.CowReuses }

// A Machine is the physical memory and the one TLB, and all the address
// spaces that use them.
type Machine struct {
	mu     sync.Mutex
	cfg    Config
	phys   []byte
	frames []frameInfo
	free   []int
	pol    Policy
	tlb    *tlb
	swap   swapStore
	spaces map[int]*Space
	nextID int
	last   int // address space of the last access, for FlushOnSwitch
	pin    int // a frame that must not be chosen: one being copied from
	stats  Stats
}

type frameInfo struct {
	maps  []mapping // the pages that map this frame: more than one when shared
	slot  int       // swap slot that holds the same bytes, or -1
	dirty bool      // changed since slot was written, as seen when a mapping left
}

type mapping struct {
	s   *Space
	vpn uint64
}

// New makes a machine.
func New(cfg Config) (*Machine, error) {
	if cfg.Frames < 2 {
		return nil, fmt.Errorf("vmem: need at least 2 frames, got %d", cfg.Frames)
	}
	if cfg.Policy == "" {
		cfg.Policy = "clock"
	}
	if cfg.TLBSets == 0 {
		cfg.TLBSets = 16
	}
	if cfg.TLBWays == 0 {
		cfg.TLBWays = 4
	}
	if cfg.TLBSets < 1 || cfg.TLBWays < 1 {
		return nil, fmt.Errorf("vmem: TLB of %d sets of %d ways", cfg.TLBSets, cfg.TLBWays)
	}
	pol, err := NewPolicy(cfg.Policy, cfg.Frames)
	if err != nil {
		return nil, err
	}
	m := &Machine{
		cfg: cfg, phys: make([]byte, cfg.Frames*PageSize), frames: make([]frameInfo, cfg.Frames),
		pol: pol, tlb: newTLB(cfg.TLBSets, cfg.TLBWays), spaces: map[int]*Space{},
		swap: swapStore{data: map[int][]byte{}, refs: map[int]int{}}, last: -1, pin: -1,
	}
	for f := cfg.Frames - 1; f >= 0; f-- {
		m.frames[f].slot = -1
		m.free = append(m.free, f)
	}
	return m, nil
}

// Stats reads the counts.
func (m *Machine) Stats() Stats {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.stats
}

// FreeFrames is how many frames hold no page.
func (m *Machine) FreeFrames() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.free)
}

// SwapPages is how many pages swap holds.
func (m *Machine) SwapPages() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.swap.data)
}

func (m *Machine) page(f int) []byte { return m.phys[f*PageSize : (f+1)*PageSize] }

// A pte is one entry of the page table. A page is in one of three states:
// present, in frame; swapped, in slot; or neither, when it is zeros that
// have never been touched.
type pte struct {
	present, swapped bool
	frame, slot      int
	writable         bool // what the hardware allows: not so while shared
	cow              bool // the page was shared at a fork, so a write must look
	accessed, dirty  bool // set by hardware on use and on write
}

type table struct {
	next [1 << levelBits]*table
	leaf [1 << levelBits]*pte
}

// A Space is one process's view: a page table and the ranges that are mapped.
type Space struct {
	m      *Machine
	asid   int
	root   *table
	vmas   []vma // sorted, not overlapping
	closed bool
}

type vma struct {
	lo, hi   uint64 // pages, [lo, hi)
	writable bool
}

// NewSpace makes an empty address space.
func (m *Machine) NewSpace() *Space {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.newSpace()
}

func (m *Machine) newSpace() *Space {
	s := &Space{m: m, asid: m.nextID, root: new(table)}
	m.nextID++
	m.spaces[s.asid] = s
	return s
}

func index(vpn uint64, level int) int {
	return int(vpn>>((levels-1-level)*levelBits)) & (1<<levelBits - 1)
}

// ANCHOR: walk

// walk finds the entry of a page, going down the three levels. Without
// create, a level that has no table means the page has never been touched.
func (s *Space) walk(vpn uint64, create bool) *pte {
	t := s.root
	for l := 0; l < levels-1; l++ {
		i := index(vpn, l)
		if t.next[i] == nil {
			if !create {
				return nil
			}
			t.next[i] = new(table)
		}
		t = t.next[i]
	}
	i := index(vpn, levels-1)
	if t.leaf[i] == nil {
		if !create {
			return nil
		}
		t.leaf[i] = new(pte)
	}
	return t.leaf[i]
}

// ANCHOR_END: walk

// each calls fn on every entry that exists for a page in [lo, hi), skipping
// the parts of the tree that were never built.
func (t *table) each(level int, base, lo, hi uint64, fn func(vpn uint64, p *pte)) {
	span := uint64(1) << ((levels - 1 - level) * levelBits)
	for i := range t.next {
		start := base + uint64(i)*span
		if start+span <= lo || start >= hi {
			continue
		}
		if level == levels-1 {
			if p := t.leaf[i]; p != nil {
				fn(start, p)
			}
		} else if n := t.next[i]; n != nil {
			n.each(level+1, start, lo, hi, fn)
		}
	}
}

func (s *Space) vmaFor(vpn uint64) *vma {
	i := sort.Search(len(s.vmas), func(i int) bool { return s.vmas[i].hi > vpn })
	if i < len(s.vmas) && s.vmas[i].lo <= vpn {
		return &s.vmas[i]
	}
	return nil
}

// span turns an address and a length into the pages they cover.
func span(addr, length uint64) (lo, hi uint64, err error) {
	if addr%PageSize != 0 {
		return 0, 0, fmt.Errorf("vmem: address %#x is not at the start of a page", addr)
	}
	if length == 0 {
		return 0, 0, errors.New("vmem: a range of no bytes")
	}
	if addr >= MaxAddr || length > MaxAddr-addr {
		return 0, 0, ErrRange
	}
	return addr >> PageBits, (addr + length + PageSize - 1) >> PageBits, nil
}

// Map makes [addr, addr+length) usable, rounded up to whole pages. Nothing
// is in memory until it is first used, and then it is zeros.
func (s *Space) Map(addr, length uint64, writable bool) error {
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	if s.closed {
		return ErrClosed
	}
	lo, hi, err := span(addr, length)
	if err != nil {
		return err
	}
	i := sort.Search(len(s.vmas), func(i int) bool { return s.vmas[i].hi > lo })
	if i < len(s.vmas) && s.vmas[i].lo < hi {
		return ErrOverlap
	}
	s.vmas = append(s.vmas, vma{})
	copy(s.vmas[i+1:], s.vmas[i:])
	s.vmas[i] = vma{lo, hi, writable}
	return nil
}

// Unmap removes the pages in [addr, addr+length), rounded up to whole pages,
// from whatever is mapped there, and frees their frames and swap. Pages
// that were not mapped are left alone.
func (s *Space) Unmap(addr, length uint64) error {
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	if s.closed {
		return ErrClosed
	}
	lo, hi, err := span(addr, length)
	if err != nil {
		return err
	}
	s.drop(lo, hi)
	var kept []vma
	for _, v := range s.vmas {
		if v.hi <= lo || v.lo >= hi {
			kept = append(kept, v)
			continue
		}
		if v.lo < lo {
			kept = append(kept, vma{v.lo, lo, v.writable})
		}
		if v.hi > hi {
			kept = append(kept, vma{hi, v.hi, v.writable})
		}
	}
	s.vmas = kept
	return nil
}

func (s *Space) drop(lo, hi uint64) {
	s.root.each(0, 0, lo, hi, func(vpn uint64, p *pte) { s.m.dropMapping(s, vpn, p) })
}

// Close ends the address space and gives back everything it held.
func (s *Space) Close() {
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	if s.closed {
		return
	}
	s.drop(0, maxPage)
	s.closed = true
	s.vmas = nil
	delete(s.m.spaces, s.asid)
}

// Resident is how many of the space's pages are in memory.
func (s *Space) Resident() int {
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	n := 0
	s.root.each(0, 0, 0, maxPage, func(_ uint64, p *pte) {
		if p.present {
			n++
		}
	})
	return n
}

// Read copies len(p) bytes from the address space into p. A read that
// reaches an unmapped page fails after copying what came before it.
func (s *Space) Read(addr uint64, p []byte) error { return s.access(addr, p, false) }

// Write copies p into the address space. A write that reaches an unmapped or
// read-only page fails after writing what came before it.
func (s *Space) Write(addr uint64, p []byte) error { return s.access(addr, p, true) }

// Access touches the page that holds addr, as a read or a write would, and
// moves no bytes: for a program that is only a string of addresses.
func (s *Space) Access(addr uint64, write bool) error {
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	if s.closed {
		return ErrClosed
	}
	if addr >= MaxAddr {
		return ErrRange
	}
	_, err := s.m.translate(s, addr, write)
	return err
}

func (s *Space) access(addr uint64, p []byte, write bool) error {
	m := s.m
	m.mu.Lock()
	defer m.mu.Unlock()
	if s.closed {
		return ErrClosed
	}
	if addr >= MaxAddr || uint64(len(p)) > MaxAddr-addr {
		return ErrRange
	}
	for len(p) > 0 {
		off := int(addr & (PageSize - 1))
		n := min(len(p), PageSize-off)
		f, err := m.translate(s, addr, write)
		if err != nil {
			return err
		}
		if write {
			copy(m.page(f)[off:off+n], p[:n])
		} else {
			copy(p[:n], m.page(f)[off:off+n])
		}
		p, addr = p[n:], addr+uint64(n)
	}
	return nil
}

// ANCHOR: translate

// translate turns an address into a frame. A hit in the TLB costs nothing
// more; a miss walks the table, and a table entry that does not allow the
// access is a fault, which is handled and the walk made again.
func (m *Machine) translate(s *Space, addr uint64, write bool) (int, error) {
	vpn := addr >> PageBits
	m.stats.Accesses++
	if m.cfg.FlushOnSwitch && m.last != s.asid && m.last >= 0 {
		m.tlb.flush()
		m.stats.Flushes++
	}
	m.last = s.asid
	if e := m.tlb.lookup(s.asid, vpn); e != nil {
		switch {
		case !write || e.writable && e.dirty:
			return m.hit(e), nil
		case e.writable:
			// The first write through this entry: the table's dirty bit is
			// still off, and hardware turns it on.
			s.walk(vpn, false).dirty = true
			e.dirty = true
			m.stats.DirtyUpdates++
			return m.hit(e), nil
		}
		m.tlb.invalidate(s.asid, vpn) // read-only here: the table decides
	}
	m.stats.TLBMisses++
	xlat.Inc("walk")
	m.stats.WalkReads += levels
	for {
		p := s.walk(vpn, false)
		if p == nil || !p.present || write && !p.writable {
			if err := m.fault(s, vpn, write); err != nil {
				return 0, err
			}
			continue
		}
		p.accessed = true
		if write {
			p.dirty = true
		}
		m.tlb.fill(s.asid, vpn, p.frame, p.writable, p.dirty)
		m.pol.Touch(p.frame)
		return p.frame, nil
	}
}

func (m *Machine) hit(e *tlbEntry) int {
	m.stats.TLBHits++
	xlat.Inc("hit")
	m.pol.Touch(e.frame)
	return e.frame
}

// ANCHOR_END: translate

// ANCHOR: fault

// fault makes the access possible, or says why it cannot be.
func (m *Machine) fault(s *Space, vpn uint64, write bool) error {
	v := s.vmaFor(vpn)
	if v == nil {
		faultCount.Inc("refused")
		return ErrSegv
	}
	if write && !v.writable {
		faultCount.Inc("refused")
		return ErrProt
	}
	p := s.walk(vpn, true)
	if p.present {
		return m.breakShare(s, vpn, p)
	}
	return m.bringIn(s, vpn, p, v)
}

// bringIn gives a page that is not in memory a frame, filled from swap if it
// was there and with zeros if it never was.
func (m *Machine) bringIn(s *Space, vpn uint64, p *pte, v *vma) error {
	f := m.getFrame()
	slot := -1
	if p.swapped {
		copy(m.page(f), m.swap.data[p.slot])
		if m.swap.refs[p.slot] == 1 {
			slot = p.slot // the frame now holds the slot's only reference, and its bytes
		} else {
			m.swap.release(p.slot) // others share it: this page is a copy of its own
		}
		p.swapped = false
		m.stats.SwapIns++
		faultCount.Inc("swap in")
		swapCount.Inc("in")
	} else {
		clear(m.page(f))
		m.stats.ZeroFills++
		faultCount.Inc("zero fill")
	}
	m.frames[f] = frameInfo{maps: []mapping{{s, vpn}}, slot: slot}
	*p = pte{present: true, frame: f, cow: p.cow, writable: v.writable && !p.cow}
	m.pol.Load(f)
	return nil
}

// breakShare handles a write to a present page that the table marks
// read-only, which can only be a page shared since a fork. If the frame has
// no other user left, the page may simply be written. Otherwise it is copied
// into a frame of its own first.
func (m *Machine) breakShare(s *Space, vpn uint64, p *pte) error {
	old := p.frame
	fi := &m.frames[old]
	m.tlb.invalidate(s.asid, vpn)
	if !p.cow {
		return ErrProt
	}
	if len(fi.maps) == 1 {
		p.cow, p.writable = false, true
		m.stats.CowReuses++
		faultCount.Inc("copy on write")
		return nil
	}
	m.pin = old // taking a frame must not push out the one being copied
	f := m.getFrame()
	m.pin = -1
	copy(m.page(f), m.page(old))
	fi.leave(s, vpn, p)
	m.frames[f] = frameInfo{maps: []mapping{{s, vpn}}, slot: -1}
	*p = pte{present: true, frame: f, writable: true}
	m.pol.Load(f)
	m.stats.CowCopies++
	faultCount.Inc("copy on write")
	return nil
}

// ANCHOR_END: fault

// leave takes a page's mapping off a frame, remembering whether the page had
// changed it.
func (fi *frameInfo) leave(s *Space, vpn uint64, p *pte) {
	if p.dirty {
		fi.dirty = true
	}
	for i, mp := range fi.maps {
		if mp.s == s && mp.vpn == vpn {
			fi.maps = append(fi.maps[:i], fi.maps[i+1:]...)
			return
		}
	}
	panic("vmem: a page is mapped to a frame that does not list it")
}

// ANCHOR: evict

// getFrame returns an empty frame, pushing a page out if there is none.
func (m *Machine) getFrame() int {
	if n := len(m.free); n > 0 {
		f := m.free[n-1]
		m.free = m.free[:n-1]
		return f
	}
	f := m.pol.Victim((*view)(m))
	if f < 0 {
		panic("vmem: the policy chose no frame")
	}
	m.evict(f)
	return f
}

// evict empties a frame. Every page that maps it is marked as in swap, and
// its TLB entry dropped. The bytes are written to swap only if they are not
// there already: a page that came from a slot and has not been written since
// is dropped for nothing.
func (m *Machine) evict(f int) {
	fi := &m.frames[f]
	dirty := fi.dirty
	for _, mp := range fi.maps {
		p := mp.s.walk(mp.vpn, false)
		dirty = dirty || p.dirty
		m.tlb.invalidate(mp.s.asid, mp.vpn)
	}
	slot := fi.slot
	switch {
	case slot < 0:
		slot = m.swap.alloc()
		m.swap.data[slot] = append([]byte(nil), m.page(f)...)
		m.stats.SwapOuts++
		swapCount.Inc("out")
	case dirty:
		copy(m.swap.data[slot], m.page(f))
		m.stats.SwapOuts++
		swapCount.Inc("out")
	default:
		m.stats.CleanDrops++
		swapCount.Inc("clean")
	}
	m.swap.refs[slot] = len(fi.maps)
	for _, mp := range fi.maps {
		p := mp.s.walk(mp.vpn, false)
		*p = pte{swapped: true, slot: slot, cow: p.cow}
	}
	*fi = frameInfo{slot: -1}
	m.pol.Drop(f)
	m.stats.Evictions++
}

// ANCHOR_END: evict

// dropMapping forgets a page, giving back its frame if it was the last to
// use it, and its place in swap likewise.
func (m *Machine) dropMapping(s *Space, vpn uint64, p *pte) {
	switch {
	case p.present:
		f := p.frame
		fi := &m.frames[f]
		fi.leave(s, vpn, p)
		m.tlb.invalidate(s.asid, vpn)
		if len(fi.maps) == 0 {
			if fi.slot >= 0 {
				m.swap.release(fi.slot)
			}
			*fi = frameInfo{slot: -1}
			m.pol.Drop(f)
			m.free = append(m.free, f)
		}
	case p.swapped:
		m.swap.release(p.slot)
	}
	*p = pte{}
}

// view lets a policy see the frames' reference bits, which live in the
// table entries of every page that maps a frame.
type view Machine

func (v *view) Referenced(f int) bool {
	m := (*Machine)(v)
	for _, mp := range m.frames[f].maps {
		if mp.s.walk(mp.vpn, false).accessed {
			return true
		}
	}
	return false
}

// Clear turns the bit off, and drops the TLB entry that would have kept it
// from being turned on again by the next use.
func (v *view) Clear(f int) {
	m := (*Machine)(v)
	for _, mp := range m.frames[f].maps {
		mp.s.walk(mp.vpn, false).accessed = false
		m.tlb.invalidate(mp.s.asid, mp.vpn)
	}
}

func (v *view) Pinned(f int) bool { return f == v.pin }

// Fork makes a second address space with the same mappings and the same
// contents, without copying a page. Every writable page is shared and marked
// read-only in both, and whichever writes first gets a copy.
func (s *Space) Fork() (*Space, error) {
	m := s.m
	m.mu.Lock()
	defer m.mu.Unlock()
	if s.closed {
		return nil, ErrClosed
	}
	child := m.newSpace()
	child.vmas = append([]vma(nil), s.vmas...)
	s.root.each(0, 0, 0, maxPage, func(vpn uint64, p *pte) {
		if !p.present && !p.swapped {
			return
		}
		c := child.walk(vpn, true)
		*c = *p
		if s.vmaFor(vpn).writable {
			p.cow, c.cow = true, true
			p.writable, c.writable = false, false
			if p.present {
				m.tlb.invalidate(s.asid, vpn)
			}
		}
		if p.present {
			m.frames[p.frame].maps = append(m.frames[p.frame].maps, mapping{child, vpn})
		} else {
			m.swap.refs[p.slot]++
		}
	})
	return child, nil
}

// swapStore is the disk behind memory: slots of one page each, which more
// than one swapped-out page may share after a fork.
type swapStore struct {
	data map[int][]byte
	refs map[int]int
	next int
	free []int
}

// alloc makes a slot with one reference.
func (w *swapStore) alloc() int {
	var slot int
	if n := len(w.free); n > 0 {
		slot, w.free = w.free[n-1], w.free[:n-1]
	} else {
		slot, w.next = w.next, w.next+1
	}
	w.refs[slot] = 1
	return slot
}

func (w *swapStore) release(slot int) {
	if w.refs[slot]--; w.refs[slot] == 0 {
		delete(w.refs, slot)
		delete(w.data, slot)
		w.free = append(w.free, slot)
	}
}
