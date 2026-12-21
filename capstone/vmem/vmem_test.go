package vmem

import (
	"bytes"
	"errors"
	"fmt"
	"math/rand/v2"
	"testing"
)

func newMachine(t *testing.T, cfg Config) *Machine {
	t.Helper()
	m, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// check looks at everything the machine keeps and finds whether the parts
// agree about what is where.
func check(t *testing.T, m *Machine) {
	t.Helper()
	m.mu.Lock()
	defer m.mu.Unlock()
	listed := map[int]int{} // frame -> pages that say they map it
	swapped := map[int]int{}
	for _, s := range m.spaces {
		s.root.each(0, 0, 0, maxPage, func(vpn uint64, p *pte) {
			switch {
			case p.present && p.swapped:
				t.Fatalf("page %d of space %d is both in memory and in swap", vpn, s.asid)
			case p.present:
				listed[p.frame]++
				found := false
				for _, mp := range m.frames[p.frame].maps {
					found = found || mp.s == s && mp.vpn == vpn
				}
				if !found {
					t.Fatalf("page %d of space %d is in frame %d, which does not list it", vpn, s.asid, p.frame)
				}
				if s.vmaFor(vpn) == nil {
					t.Fatalf("page %d of space %d is in memory and not mapped", vpn, s.asid)
				}
			case p.swapped:
				swapped[p.slot]++
				if s.vmaFor(vpn) == nil {
					t.Fatalf("page %d of space %d is in swap and not mapped", vpn, s.asid)
				}
			}
		})
	}
	isFree := map[int]bool{}
	for _, f := range m.free {
		if isFree[f] {
			t.Fatalf("frame %d is free twice", f)
		}
		isFree[f] = true
	}
	for f, fi := range m.frames {
		switch {
		case isFree[f] && (len(fi.maps) != 0 || fi.slot != -1):
			t.Fatalf("free frame %d is in use", f)
		case !isFree[f] && len(fi.maps) == 0:
			t.Fatalf("frame %d is lost: neither free nor mapped", f)
		case len(fi.maps) != listed[f]:
			t.Fatalf("frame %d lists %d pages, and %d name it", f, len(fi.maps), listed[f])
		}
		if fi.slot >= 0 {
			swapped[fi.slot]++ // a resident frame holds one reference to its slot
			if m.swap.refs[fi.slot] != 1 {
				t.Fatalf("frame %d holds slot %d, which has %d references", f, fi.slot, m.swap.refs[fi.slot])
			}
		}
	}
	for slot, n := range m.swap.refs {
		if swapped[slot] != n {
			t.Fatalf("slot %d has %d references and %d holders", slot, n, swapped[slot])
		}
		if _, ok := m.swap.data[slot]; !ok {
			t.Fatalf("slot %d has references and no bytes", slot)
		}
	}
	if len(m.swap.data) != len(m.swap.refs) {
		t.Fatalf("swap holds %d slots of bytes and %d of references", len(m.swap.data), len(m.swap.refs))
	}
	for _, e := range m.tlb.e {
		if !e.valid {
			continue
		}
		s := m.spaces[e.asid]
		if s == nil {
			t.Fatalf("TLB entry for a closed space %d", e.asid)
		}
		p := s.walk(e.vpn, false)
		if p == nil || !p.present || p.frame != e.frame || e.writable != p.writable || e.dirty && !p.dirty {
			t.Fatalf("TLB entry %+v does not match the table's %+v", e, p)
		}
	}
}

func TestReadWrite(t *testing.T) {
	m := newMachine(t, Config{Frames: 4})
	s := m.NewSpace()
	must(t, s.Map(0x10000, 3*PageSize, true))
	data := bytes.Repeat([]byte("virtual "), 1100) // crosses two page boundaries
	must(t, s.Write(0x10000+100, data))
	got := make([]byte, len(data))
	must(t, s.Read(0x10000+100, got))
	if !bytes.Equal(got, data) {
		t.Fatal("read back something else")
	}
	zero := make([]byte, 50)
	must(t, s.Read(0x10000, zero))
	if !bytes.Equal(zero, make([]byte, 50)) {
		t.Error("memory before the write is not zeros")
	}
	if got := s.Resident(); got != 3 {
		t.Errorf("%d pages resident, want 3", got)
	}
	check(t, m)
}

func TestFaultsAndRefusals(t *testing.T) {
	m := newMachine(t, Config{Frames: 4})
	s := m.NewSpace()
	must(t, s.Map(0x4000, PageSize, true))
	must(t, s.Map(0x8000, PageSize, false))
	buf := make([]byte, 8)
	for _, c := range []struct {
		name string
		err  error
		want error
	}{
		{"read of nothing", s.Read(0x1000, buf), ErrSegv},
		{"write of nothing", s.Write(0x6000, buf), ErrSegv},
		{"write to read-only", s.Write(0x8000, buf), ErrProt},
		{"read from read-only", s.Read(0x8000, buf), nil},
		{"past the end", s.Read(MaxAddr-4, buf), ErrRange},
		{"far past the end", s.Write(MaxAddr+10, buf), ErrRange},
		{"overlap", s.Map(0x4000, 10, true), ErrOverlap},
		{"overlap above", s.Map(0x3000, 2*PageSize, true), ErrOverlap},
		{"unaligned", s.Map(0x4001, 10, true), errors.New("")},
		{"empty", s.Map(0x20000, 0, true), errors.New("")},
	} {
		if c.want == nil && c.err != nil || c.want != nil && c.err == nil || errors.Is(c.want, ErrSegv) && !errors.Is(c.err, ErrSegv) ||
			errors.Is(c.want, ErrProt) && !errors.Is(c.err, ErrProt) || errors.Is(c.want, ErrRange) && !errors.Is(c.err, ErrRange) ||
			errors.Is(c.want, ErrOverlap) && !errors.Is(c.err, ErrOverlap) {
			t.Errorf("%s: got %v, want %v", c.name, c.err, c.want)
		}
	}
	// a write that crosses into a page that is not there stops there
	must(t, s.Write(0x4000+PageSize-2, []byte{1, 2}))
	if err := s.Write(0x4000+PageSize-2, []byte{9, 9, 9, 9}); !errors.Is(err, ErrSegv) {
		t.Errorf("got %v, want a segmentation fault", err)
	}
	two := make([]byte, 2)
	must(t, s.Read(0x4000+PageSize-2, two))
	if two[0] != 9 || two[1] != 9 {
		t.Errorf("the first part of a write that failed was not made: %v", two)
	}
	s.Close()
	if err := s.Read(0x4000, buf); !errors.Is(err, ErrClosed) {
		t.Errorf("got %v on a closed space", err)
	}
	check(t, m)
}

// A page that is pushed out and brought back is what it was.
func TestSwapRoundTrip(t *testing.T) {
	for _, policy := range []string{"fifo", "lru", "clock"} {
		t.Run(policy, func(t *testing.T) {
			m := newMachine(t, Config{Frames: 3, Policy: policy})
			s := m.NewSpace()
			const pages = 10
			must(t, s.Map(0, pages*PageSize, true))
			for p := range pages {
				must(t, s.Write(uint64(p)*PageSize+7, []byte(fmt.Sprintf("page %d", p))))
				check(t, m)
			}
			if m.SwapPages() != pages-3 || s.Resident() != 3 {
				t.Errorf("%d pages in swap and %d resident, want %d and 3", m.SwapPages(), s.Resident(), pages-3)
			}
			for p := range pages {
				got := make([]byte, 7)
				must(t, s.Read(uint64(p)*PageSize+7, got))
				if want := fmt.Sprintf("page %d", p); string(got[:len(want)]) != want {
					t.Fatalf("page %d came back as %q", p, got)
				}
				check(t, m)
			}
			if st := m.Stats(); st.SwapIns == 0 || st.SwapOuts == 0 || st.Evictions < pages-3 {
				t.Errorf("stats %+v show no paging", st)
			}
		})
	}
}

// A page that came from swap and was not written to need not go back.
func TestCleanPagesAreDropped(t *testing.T) {
	m := newMachine(t, Config{Frames: 2, Policy: "fifo"})
	s := m.NewSpace()
	must(t, s.Map(0, 4*PageSize, true))
	b := []byte{0}
	for p := range 4 {
		must(t, s.Write(uint64(p)*PageSize, []byte{byte(p + 1)}))
	}
	out := m.Stats().SwapOuts
	for round := range 3 { // read only, round after round: every eviction is of a clean page
		for p := range 4 {
			must(t, s.Read(uint64(p)*PageSize, b))
			if b[0] != byte(p+1) {
				t.Fatalf("round %d: page %d holds %d", round, p, b[0])
			}
		}
	}
	st := m.Stats()
	if st.CleanDrops == 0 {
		t.Error("no clean page was dropped")
	}
	if st.SwapOuts > out+2 { // the two dirty pages left from the writes, at most
		t.Errorf("%d writes to swap, %d before the reads", st.SwapOuts, out)
	}
	// a write after a read makes it dirty again, and the new bytes survive
	must(t, s.Write(0, []byte{42}))
	for p := 1; p < 4; p++ {
		must(t, s.Read(uint64(p)*PageSize, b))
	}
	must(t, s.Read(0, b))
	if b[0] != 42 {
		t.Errorf("a page written after a clean drop came back as %d", b[0])
	}
	check(t, m)
}

func TestForkSharesUntilWritten(t *testing.T) {
	m := newMachine(t, Config{Frames: 16})
	parent := m.NewSpace()
	const pages = 6
	must(t, parent.Map(0, pages*PageSize, true))
	for p := range pages {
		must(t, parent.Write(uint64(p)*PageSize, []byte{byte(p)}))
	}
	used := 16 - m.FreeFrames()
	child, err := parent.Fork()
	must(t, err)
	if 16-m.FreeFrames() != used {
		t.Fatal("fork copied pages")
	}
	b := []byte{0}
	for p := range pages {
		must(t, child.Read(uint64(p)*PageSize, b))
		if b[0] != byte(p) {
			t.Fatalf("the child sees %d in page %d", b[0], p)
		}
	}
	if 16-m.FreeFrames() != used || m.Stats().CowCopies != 0 {
		t.Fatal("reading copied a page")
	}
	must(t, child.Write(2*PageSize, []byte{99}))
	if st := m.Stats(); st.CowCopies != 1 || 16-m.FreeFrames() != used+1 {
		t.Errorf("one write made %d copies and used %d more frames", st.CowCopies, 16-m.FreeFrames()-used)
	}
	must(t, parent.Read(2*PageSize, b))
	if b[0] != 2 {
		t.Errorf("the parent sees the child's write: %d", b[0])
	}
	must(t, parent.Write(3*PageSize, []byte{77}))
	must(t, child.Read(3*PageSize, b))
	if b[0] != 3 {
		t.Errorf("the child sees the parent's write: %d", b[0])
	}
	// the child has gone, so the parent is the last to use page 4: no copy
	child.Close()
	before := m.Stats()
	must(t, parent.Write(4*PageSize, []byte{55}))
	if st := m.Stats(); st.CowCopies != before.CowCopies || st.CowReuses != before.CowReuses+1 {
		t.Errorf("the last user of a shared page copied it: %+v", st)
	}
	check(t, m)
	parent.Close()
	if m.FreeFrames() != 16 || m.SwapPages() != 0 {
		t.Errorf("%d frames free and %d pages in swap after both ended", m.FreeFrames(), m.SwapPages())
	}
	check(t, m)
}

// Pages that are shared and then pushed out are shared in swap, and come
// back separate.
func TestForkOfSwappedPages(t *testing.T) {
	m := newMachine(t, Config{Frames: 3, Policy: "lru"})
	parent := m.NewSpace()
	must(t, parent.Map(0, 8*PageSize, true))
	for p := range 8 {
		must(t, parent.Write(uint64(p)*PageSize, []byte{byte(10 + p)}))
	}
	child, err := parent.Fork()
	must(t, err)
	check(t, m)
	b := []byte{0}
	for p := range 8 {
		must(t, child.Write(uint64(p)*PageSize, []byte{byte(50 + p)}))
		check(t, m)
	}
	for p := range 8 {
		must(t, parent.Read(uint64(p)*PageSize, b))
		if b[0] != byte(10+p) {
			t.Fatalf("parent page %d is %d", p, b[0])
		}
		must(t, child.Read(uint64(p)*PageSize, b))
		if b[0] != byte(50+p) {
			t.Fatalf("child page %d is %d", p, b[0])
		}
	}
	check(t, m)
}

func TestUnmap(t *testing.T) {
	m := newMachine(t, Config{Frames: 4})
	s := m.NewSpace()
	must(t, s.Map(0, 8*PageSize, true))
	for p := range 8 {
		must(t, s.Write(uint64(p)*PageSize, []byte{1}))
	}
	must(t, s.Unmap(2*PageSize, 3*PageSize)) // pages 2, 3, 4
	b := []byte{0}
	for _, p := range []uint64{2, 3, 4} {
		if err := s.Read(p*PageSize, b); !errors.Is(err, ErrSegv) {
			t.Errorf("page %d: got %v after unmap", p, err)
		}
	}
	for _, p := range []uint64{0, 1, 5, 6, 7} {
		must(t, s.Read(p*PageSize, b))
		if b[0] != 1 {
			t.Errorf("page %d lost its contents", p)
		}
	}
	// mapped again, it is zeros
	must(t, s.Map(3*PageSize, PageSize, true))
	must(t, s.Read(3*PageSize, b))
	if b[0] != 0 {
		t.Errorf("a page mapped again holds %d", b[0])
	}
	check(t, m)
	s.Close()
	if m.FreeFrames() != 4 || m.SwapPages() != 0 {
		t.Errorf("%d frames free and %d pages in swap after close", m.FreeFrames(), m.SwapPages())
	}
}

func TestTLBReach(t *testing.T) {
	m := newMachine(t, Config{Frames: 64, TLBSets: 4, TLBWays: 2}) // 8 entries
	s := m.NewSpace()
	must(t, s.Map(0, 32*PageSize, true))
	sweep := func(pages int) (hits, misses int) {
		before := m.Stats()
		for range 10 {
			for p := range pages {
				must(t, s.Access(uint64(p)*PageSize, false))
			}
		}
		after := m.Stats()
		return after.TLBHits - before.TLBHits, after.TLBMisses - before.TLBMisses
	}
	sweep(8) // fault everything in and warm the TLB
	if hits, misses := sweep(8); misses != 0 || hits != 80 {
		t.Errorf("8 pages in an 8-entry TLB: %d hits and %d misses", hits, misses)
	}
	sweep(16)
	if hits, misses := sweep(16); hits != 0 || misses != 160 {
		t.Errorf("16 pages swept in order through an 8-entry TLB: %d hits and %d misses, want all misses", hits, misses)
	}
	check(t, m)
}

func TestAddressSpaceNumbers(t *testing.T) {
	run := func(flush bool) Stats {
		m := newMachine(t, Config{Frames: 16, FlushOnSwitch: flush})
		a, b := m.NewSpace(), m.NewSpace()
		must(t, a.Map(0, 4*PageSize, true))
		must(t, b.Map(0, 4*PageSize, true))
		for range 20 { // the two spaces use the same addresses, and must not mix
			for p := range 4 {
				must(t, a.Write(uint64(p)*PageSize, []byte{1}))
				must(t, b.Write(uint64(p)*PageSize, []byte{2}))
			}
		}
		x := []byte{0}
		must(t, a.Read(0, x))
		if x[0] != 1 {
			t.Fatal("one space sees the other's page")
		}
		check(t, m)
		return m.Stats()
	}
	tagged, flushed := run(false), run(true)
	if tagged.Flushes != 0 || flushed.Flushes < 100 {
		t.Errorf("flushes: %d with numbers, %d without", tagged.Flushes, flushed.Flushes)
	}
	if tagged.TLBMisses >= flushed.TLBMisses/4 {
		t.Errorf("misses: %d with numbers, %d without", tagged.TLBMisses, flushed.TLBMisses)
	}
}

func TestFirstWriteSetsDirty(t *testing.T) {
	m := newMachine(t, Config{Frames: 4})
	s := m.NewSpace()
	must(t, s.Map(0, PageSize, true))
	must(t, s.Access(0, false)) // in the TLB, with the dirty bit off
	must(t, s.Access(0, true))  // a hit, but the table must be told
	must(t, s.Access(0, true))
	if st := m.Stats(); st.DirtyUpdates != 1 || st.TLBMisses != 1 || st.TLBHits != 2 {
		t.Errorf("stats %+v, want one dirty update, one miss and two hits", st)
	}
	if p := s.walk(0, false); !p.dirty || !p.accessed {
		t.Errorf("entry %+v", p)
	}
}

// Clock must see use that hits in the TLB. It does, since it clears the bit
// and the TLB entry together, so that the next use is seen. FIFO has no way
// to know the page is hot.
func TestClockSeesHotPages(t *testing.T) {
	back := map[string]int{}
	for _, policy := range []string{"clock", "fifo"} {
		m := newMachine(t, Config{Frames: 4, Policy: policy})
		s := m.NewSpace()
		must(t, s.Map(0, 64*PageSize, true))
		for cold := 1; cold < 60; cold++ {
			for range 3 {
				must(t, s.Access(0, false))
			}
			must(t, s.Access(uint64(cold)*PageSize, false))
		}
		back[policy] = m.Stats().SwapIns
		check(t, m)
	}
	if back["clock"] > 3 || back["fifo"] < 10 {
		t.Errorf("pages read back from swap: %v", back)
	}
}

// Many random operations on several spaces, against a model that is nothing
// but bytes. Memory is far smaller than what is used.
func TestAgainstModel(t *testing.T) {
	type model struct {
		writable map[uint64]bool   // mapped pages
		data     map[uint64][]byte // pages that have been written
	}
	clone := func(a *model) *model {
		b := &model{map[uint64]bool{}, map[uint64][]byte{}}
		for k, v := range a.writable {
			b.writable[k] = v
		}
		for k, v := range a.data {
			b.data[k] = append([]byte(nil), v...)
		}
		return b
	}
	for _, policy := range []string{"fifo", "lru", "clock"} {
		for seed := uint64(1); seed <= 3; seed++ {
			t.Run(fmt.Sprint(policy, seed), func(t *testing.T) {
				rng := rand.New(rand.NewPCG(seed, 99))
				m := newMachine(t, Config{Frames: 3 + int(seed), Policy: policy, TLBSets: 2, TLBWays: 2})
				type proc struct {
					s *Space
					m *model
				}
				const pages = 12
				first := &proc{m.NewSpace(), &model{map[uint64]bool{}, map[uint64][]byte{}}}
				must(t, first.s.Map(0, 8*PageSize, true))
				must(t, first.s.Map(8*PageSize, 4*PageSize, false))
				for p := uint64(0); p < pages; p++ {
					first.m.writable[p] = p < 8
				}
				procs := []*proc{first}
				for step := range 1500 {
					pr := procs[rng.IntN(len(procs))]
					switch op := rng.IntN(100); {
					case op < 55: // write, maybe over a page boundary
						addr := uint64(rng.IntN(pages*PageSize - 1))
						buf := make([]byte, 1+rng.IntN(PageSize/2))
						buf = buf[:min(len(buf), pages*PageSize-int(addr))]
						rng.Shuffle(len(buf), func(i, j int) {})
						for i := range buf {
							buf[i] = byte(rng.IntN(256))
						}
						err := pr.s.Write(addr, buf)
						// the model does what the machine should: chunk by chunk, until one fails
						var want error
						a, rest := addr, buf
						for len(rest) > 0 && want == nil {
							vpn, off := a/PageSize, int(a%PageSize)
							n := min(len(rest), PageSize-off)
							w, mapped := pr.m.writable[vpn]
							switch {
							case !mapped:
								want = ErrSegv
							case !w:
								want = ErrProt
							default:
								if pr.m.data[vpn] == nil {
									pr.m.data[vpn] = make([]byte, PageSize)
								}
								copy(pr.m.data[vpn][off:], rest[:n])
								a, rest = a+uint64(n), rest[n:]
							}
						}
						if !errors.Is(err, want) || (want == nil) != (err == nil) {
							t.Fatalf("step %d: write got %v, want %v", step, err, want)
						}
					case op < 85: // read
						addr := uint64(rng.IntN(pages * PageSize))
						buf := make([]byte, 1+rng.IntN(300))
						buf = buf[:min(len(buf), pages*PageSize-int(addr))]
						err := pr.s.Read(addr, buf)
						var want error
						for a := addr; a < addr+uint64(len(buf)) && want == nil; a += PageSize - a%PageSize {
							if _, ok := pr.m.writable[a/PageSize]; !ok {
								want = ErrSegv
							}
						}
						if (want == nil) != (err == nil) {
							t.Fatalf("step %d: read got %v, want %v", step, err, want)
						}
						if err == nil {
							for i, got := range buf {
								a := addr + uint64(i)
								var w byte
								if d := pr.m.data[a/PageSize]; d != nil {
									w = d[a%PageSize]
								}
								if got != w {
									t.Fatalf("step %d: byte %#x is %d, want %d", step, a, got, w)
								}
							}
						}
					case op < 90 && len(procs) < 5: // fork
						c, err := pr.s.Fork()
						must(t, err)
						procs = append(procs, &proc{c, clone(pr.m)})
					case op < 94 && len(procs) > 1: // end one
						i := rng.IntN(len(procs))
						procs[i].s.Close()
						procs = append(procs[:i], procs[i+1:]...)
					default: // unmap one page and map it again, or map it read-only
						p := uint64(rng.IntN(pages))
						must(t, pr.s.Unmap(p*PageSize, 1))
						delete(pr.m.writable, p)
						delete(pr.m.data, p)
						w := rng.IntN(2) == 0
						must(t, pr.s.Map(p*PageSize, PageSize, w))
						pr.m.writable[p] = w
					}
					if step%10 == 0 {
						check(t, m)
					}
				}
				check(t, m)
				for _, pr := range procs {
					pr.s.Close()
				}
				if m.FreeFrames() != 3+int(seed) || m.SwapPages() != 0 {
					t.Errorf("%d frames free and %d pages in swap with every space closed", m.FreeFrames(), m.SwapPages())
				}
				if st := m.Stats(); st.SwapIns == 0 || st.CowCopies == 0 {
					t.Errorf("stats %+v: the run did not page or share", st)
				}
			})
		}
	}
}
