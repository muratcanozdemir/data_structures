package gcheap

import (
	"errors"
	"math/rand/v2"
	"slices"
	"testing"
)

func mustAlloc(t testing.TB, h *Heap, slots int) Addr {
	t.Helper()
	a, err := h.Alloc(slots)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func check(t testing.TB, h *Heap) {
	t.Helper()
	if err := h.Check(); err != nil {
		t.Fatal(err)
	}
}

func TestAllocStoreLoad(t *testing.T) {
	h := New(8)
	a := mustAlloc(t, h, 3)
	b := mustAlloc(t, h, 600) // two pages
	if n, _ := h.Len(a); n != 3 {
		t.Errorf("len %d", n)
	}
	if w, _ := h.Load(a, 2); w != 0 {
		t.Errorf("new slot is %d, want nil", w)
	}
	if err := h.Store(a, 0, Int(-5)); err != nil {
		t.Fatal(err)
	}
	if err := h.Store(a, 1, Ptr(b)); err != nil {
		t.Fatal(err)
	}
	if w, _ := h.Load(a, 0); AsInt(w) != -5 {
		t.Errorf("int %d", AsInt(w))
	}
	if w, _ := h.Load(a, 1); !IsPtr(w) || AsAddr(w) != b {
		t.Errorf("pointer %d", w)
	}
	if err := h.Store(b, 599, Int(7)); err != nil {
		t.Error(err)
	}
	if _, err := h.Load(a, 3); err == nil {
		t.Error("read past the end")
	}
	if err := h.Store(a, 2, Ptr(a+1)); err == nil {
		t.Error("stored a pointer into the middle of an object")
	}
	check(t, h)
}

func TestFreeErrors(t *testing.T) {
	h := New(4)
	a := mustAlloc(t, h, 2)
	if err := h.Free(a); err != nil {
		t.Fatal(err)
	}
	if err := h.Free(a); !errors.Is(err, ErrBadAddr) {
		t.Errorf("double free: %v", err)
	}
	if _, err := h.Load(a, 0); !errors.Is(err, ErrBadAddr) {
		t.Errorf("use after free: %v", err)
	}
	for _, bad := range []Addr{0, 1, a + 1, 99999} {
		if err := h.Free(bad); err == nil {
			t.Errorf("freed %d", bad)
		}
	}
	check(t, h)
	if u := h.Usage(); u.FreePages != 4 {
		t.Errorf("the empty slab was not returned: %+v", u)
	}
}

func TestSlotsReused(t *testing.T) {
	h := New(2)
	h.AutoCollect = false
	var all []Addr
	for { // fill a page of 4-word objects
		a, err := h.Alloc(3)
		if err != nil {
			break
		}
		all = append(all, a)
	}
	if len(all) != 2*PageWords/4 {
		t.Fatalf("%d objects fit", len(all))
	}
	h.Free(all[3])
	if a := mustAlloc(t, h, 2); a != all[3] {
		t.Errorf("did not reuse the freed slot: %d", a)
	}
	check(t, h)
}

func TestCollectKeepsReachableOnly(t *testing.T) {
	h := New(8)
	a, b, c, dead := mustAlloc(t, h, 2), mustAlloc(t, h, 2), mustAlloc(t, h, 2), mustAlloc(t, h, 2)
	h.Store(a, 0, Ptr(b))
	h.Store(b, 0, Ptr(c))
	h.Store(c, 0, Ptr(a)) // a cycle
	h.Store(dead, 0, Ptr(dead))
	h.AddRoot(a)
	st, err := h.Collect()
	if err != nil {
		t.Fatal(err)
	}
	if st.Marked != 3 || st.Freed != 1 {
		t.Errorf("%+v", st)
	}
	if !slices.Equal(h.Objects(), []Addr{a, b, c}) {
		t.Errorf("survivors %v", h.Objects())
	}
	if _, err := h.Load(dead, 0); err == nil {
		t.Error("garbage still readable")
	}
	check(t, h)
}

func TestDroppingTheRootFreesEverything(t *testing.T) {
	h := New(64)
	id := h.AddRoot(0)
	// A long list: no recursion to overflow.
	var head Addr
	for range 5000 {
		n := mustAlloc(t, h, 2)
		h.Store(n, 0, Ptr(head))
		head = n
		h.SetRoot(id, head)
	}
	if st, _ := h.Collect(); st.Marked != 5000 || st.Freed != 0 {
		t.Fatalf("%+v", st)
	}
	h.DropRoot(id)
	if st, _ := h.Collect(); st.Freed != 5000 {
		t.Fatalf("%+v", st)
	}
	if u := h.Usage(); u.Objects != 0 || u.FreePages != u.Pages {
		t.Errorf("leak: %+v", u)
	}
	check(t, h)
}

func TestFragmentationHealsAfterCollection(t *testing.T) {
	h := New(32)
	h.AutoCollect = false
	// Fill with small objects, keep one in every 8.
	var keep []int
	for i := 0; ; i++ {
		a, err := h.Alloc(7)
		if err != nil {
			break
		}
		if i%8 == 0 {
			keep = append(keep, h.AddRoot(a))
		}
	}
	if _, err := h.Alloc(PageWords * 4); !errors.Is(err, ErrOutOfMemory) {
		t.Fatal("heap was not full")
	}
	for _, id := range keep {
		h.DropRoot(id)
	}
	h.Collect()
	check(t, h)
	// Every page came back, so a run of 32 pages exists again.
	if _, err := h.Alloc(PageWords*32 - 1); err != nil {
		t.Errorf("a whole-heap object does not fit after collection: %v", err)
	}
}

func TestAutoCollectOnExhaustion(t *testing.T) {
	h := New(4)
	// Without roots everything allocated is garbage, so the loop never runs out.
	for range 10000 {
		mustAlloc(t, h, 30)
	}
	if h.Collections == 0 {
		t.Error("never collected")
	}
	check(t, h)
	// A heap of live data does run out.
	h = New(2)
	id := h.AddRoot(0)
	var err error
	for i := 0; err == nil && i < 100000; i++ {
		var a Addr
		if a, err = h.Alloc(30); err == nil {
			h.Store(a, 0, Ptr(h.Root(id)))
			h.SetRoot(id, a)
		}
	}
	if !errors.Is(err, ErrOutOfMemory) {
		t.Errorf("%v", err)
	}
}

// What the checker is for: damage the arena directly and see it caught.
func TestCheckFindsDamage(t *testing.T) {
	setup := func() (*Heap, Addr, Addr) {
		h := New(8)
		a, b := mustAlloc(t, h, 3), mustAlloc(t, h, 3)
		c := mustAlloc(t, h, 3)
		h.Free(c)
		h.Store(a, 0, Ptr(b))
		check(t, h)
		return h, a, c
	}
	for name, damage := range map[string]func(h *Heap, a, free Addr){
		"write after free":   func(h *Heap, a, free Addr) { h.words[free+3] = 42 },
		"dangling pointer":   func(h *Heap, a, free Addr) { h.words[a+1] = Ptr(free) },
		"pointer mid-object": func(h *Heap, a, free Addr) { h.words[a+1] = Ptr(a + 1) },
		"free list cycle":    func(h *Heap, a, free Addr) { h.words[free+1] = uint64(free) },
		"stale mark":         func(h *Heap, a, free Addr) { h.words[a] |= marked },
		"lost free slot":     func(h *Heap, a, free Addr) { h.pages[a/PageWords].nfree++ },
		"scribble on free page": func(h *Heap, a, free Addr) {
			h.words[5*PageWords+9] = 1
		},
	} {
		h, a, free := setup()
		damage(h, a, free)
		if err := h.Check(); !errors.Is(err, ErrCorrupt) {
			t.Errorf("%s: not caught (%v)", name, err)
		}
	}
	// And a collection refuses to follow a bad pointer.
	h, a, free := setup()
	h.AddRoot(a)
	h.words[a+1] = Ptr(free)
	if _, err := h.Collect(); !errors.Is(err, ErrCorrupt) {
		t.Errorf("collect followed a dangling pointer: %v", err)
	}
	h.words[a+1] = 0
	check(t, h) // and left no marks behind
}

// A model of the heap in ordinary Go, to compare it with.
type model struct {
	h     *Heap
	slots map[Addr][]uint64 // contents of every object the program may still use
	roots map[int]bool
}

func (m *model) reachable() map[Addr]bool {
	seen := map[Addr]bool{}
	var walk func(Addr)
	walk = func(a Addr) {
		if a == 0 || seen[a] {
			return
		}
		seen[a] = true
		for _, w := range m.slots[a] {
			if IsPtr(w) && w != 0 {
				walk(AsAddr(w))
			}
		}
	}
	for id := range m.roots {
		walk(m.h.Root(id))
	}
	return seen
}

// step does one random operation, and checks the heap after a collection.
func (m *model) step(t testing.TB, rng *rand.Rand) {
	h := m.h
	live := m.reachable()
	addrs := make([]Addr, 0, len(live))
	for a := range live {
		addrs = append(addrs, a)
	}
	slices.Sort(addrs)
	pick := func() Addr {
		if len(addrs) == 0 {
			return 0
		}
		return addrs[rng.IntN(len(addrs))]
	}
	switch op := rng.IntN(10); {
	case op < 3: // allocate, and root it so it cannot vanish
		n := 1 + rng.IntN(20)
		if rng.IntN(25) == 0 {
			n = 200 + rng.IntN(1500) // large
		}
		a, err := h.Alloc(n)
		if errors.Is(err, ErrOutOfMemory) {
			// Let go of everything and carry on.
			for id := range m.roots {
				h.DropRoot(id)
				delete(m.roots, id)
			}
			return
		}
		if err != nil {
			t.Fatal(err)
		}
		m.slots[a] = make([]uint64, n)
		m.roots[h.AddRoot(a)] = true
	case op < 6: // point a slot at something reachable, or nil
		a := pick()
		if a == 0 {
			return
		}
		i := rng.IntN(len(m.slots[a]))
		w := uint64(0)
		if b := pick(); b != 0 && rng.IntN(5) > 0 {
			w = Ptr(b)
		}
		if err := h.Store(a, i, w); err != nil {
			t.Fatal(err)
		}
		m.slots[a][i] = w
	case op < 7: // store an integer
		a := pick()
		if a == 0 {
			return
		}
		i, w := rng.IntN(len(m.slots[a])), Int(rng.Int64()>>1-1<<61)
		h.Store(a, i, w)
		m.slots[a][i] = w
	case op < 8: // drop a root
		for id := range m.roots {
			h.DropRoot(id)
			delete(m.roots, id)
			break
		}
	case op < 9: // move a root
		for id := range m.roots {
			h.SetRoot(id, pick())
			break
		}
	default:
		m.collect(t)
	}
}

func (m *model) collect(t testing.TB) {
	t.Helper()
	want := m.reachable()
	if _, err := m.h.Collect(); err != nil {
		t.Fatal(err)
	}
	// Exactly the reachable objects remain: none freed early, none leaked.
	var got []Addr
	got = m.h.Objects()
	var wantList []Addr
	for a := range want {
		wantList = append(wantList, a)
	}
	slices.Sort(wantList)
	if !slices.Equal(got, wantList) {
		t.Fatalf("after collection %d objects remain, want %d", len(got), len(wantList))
	}
	for a, contents := range m.slots {
		if !want[a] {
			delete(m.slots, a)
			continue
		}
		for i, w := range contents {
			if v, err := m.h.Load(a, i); err != nil || v != w {
				t.Fatalf("object %d slot %d is %d (%v), want %d", a, i, v, err, w)
			}
		}
	}
	check(t, m.h)
}

func runModel(t testing.TB, seed uint64, steps int) {
	rng := rand.New(rand.NewPCG(seed, seed))
	m := &model{h: New(24), slots: map[Addr][]uint64{}, roots: map[int]bool{}}
	for range steps {
		m.step(t, rng)
	}
	m.collect(t)
}

func TestAgainstModel(t *testing.T) {
	for seed := uint64(1); seed <= 20; seed++ {
		runModel(t, seed, 3000)
	}
}

// FuzzHeap drives the same operations from bytes the fuzzer chooses.
func FuzzHeap(f *testing.F) {
	f.Add(uint64(1), uint16(500))
	f.Add(uint64(99), uint16(2000))
	f.Fuzz(func(t *testing.T, seed uint64, steps uint16) {
		runModel(t, seed, int(steps%4000))
	})
}
