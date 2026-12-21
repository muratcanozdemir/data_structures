package vmem

// ANCHOR: tlb

// A tlb is the cache of translations that sits before the page table: a
// set-associative array whose entries say which frame a page of an address
// space is in, and whether a write through it is allowed and has already
// been noted in the table. Entries carry the address space's number, so that
// a change of process need not empty it.
type tlb struct {
	sets, ways int
	e          []tlbEntry
	now        uint64
}

type tlbEntry struct {
	valid    bool
	asid     int
	vpn      uint64
	frame    int
	writable bool
	dirty    bool // the page table already has its dirty bit on
	used     uint64
}

func newTLB(sets, ways int) *tlb {
	return &tlb{sets: sets, ways: ways, e: make([]tlbEntry, sets*ways)}
}

func (t *tlb) set(vpn uint64) []tlbEntry {
	i := int(vpn % uint64(t.sets))
	return t.e[i*t.ways : (i+1)*t.ways]
}

func (t *tlb) lookup(asid int, vpn uint64) *tlbEntry {
	set := t.set(vpn)
	for i := range set {
		if e := &set[i]; e.valid && e.asid == asid && e.vpn == vpn {
			t.now++
			e.used = t.now
			return e
		}
	}
	return nil
}

// fill puts a translation in, over an invalid entry of its set or else over
// the one used least recently.
func (t *tlb) fill(asid int, vpn uint64, frame int, writable, dirty bool) {
	set := t.set(vpn)
	pick := 0
	for i := range set {
		if !set[i].valid {
			pick = i
			break
		}
		if set[i].used < set[pick].used {
			pick = i
		}
	}
	t.now++
	set[pick] = tlbEntry{true, asid, vpn, frame, writable, dirty, t.now}
}

// invalidate drops one page's entry: what an operating system must do when
// it changes a table entry that the TLB may have copied.
func (t *tlb) invalidate(asid int, vpn uint64) {
	for i, set := 0, t.set(vpn); i < len(set); i++ {
		if set[i].valid && set[i].asid == asid && set[i].vpn == vpn {
			set[i].valid = false
		}
	}
}

func (t *tlb) flush() { clear(t.e) }

// ANCHOR_END: tlb
