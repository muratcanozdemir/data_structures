package gcheap

import "fmt"

// CollectStats say what one collection did.
type CollectStats struct {
	Marked, Freed int
	FreedWords    int
	PagesReturned int
}

// Collect frees every object that cannot be reached from a root, by marking
// what can be reached and sweeping the rest. A pointer to anything but a live
// object is corruption and stops the collection with ErrCorrupt.
func (h *Heap) Collect() (_ CollectStats, err error) {
	defer collections.Time()(&err)
	h.Collections++
	var st CollectStats
	if err := h.mark(&st); err != nil {
		h.unmark() // leave no stale marks behind
		return st, err
	}
	h.sweep(&st)
	freed.Add(float64(st.Freed))
	return st, nil
}

// mark sets the mark bit of everything reachable, with a stack of objects
// still to scan, so a long chain or a cycle cannot overflow the call stack.
func (h *Heap) mark(st *CollectStats) error {
	var stack []Addr
	visit := func(from string, a Addr) error {
		if _, err := h.object(a); err != nil {
			return fmt.Errorf("%w: %s points at %d", ErrCorrupt, from, a)
		}
		if h.words[a]&marked == 0 {
			h.words[a] |= marked
			st.Marked++
			stack = append(stack, a)
		}
		return nil
	}
	for id, a := range h.roots {
		if a != 0 {
			if err := visit(fmt.Sprintf("root %d", id), a); err != nil {
				return err
			}
		}
	}
	for len(stack) > 0 {
		a := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		n := int(h.words[a] >> lenShift)
		for i := 0; i < n; i++ {
			if w := h.words[int(a)+1+i]; IsPtr(w) && w != 0 {
				if err := visit(fmt.Sprintf("object %d slot %d", a, i), AsAddr(w)); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func (h *Heap) unmark() {
	h.each(func(_ int, a Addr) { h.words[a] &^= marked })
}

// sweep frees every unmarked object and clears the marks of the rest.
func (h *Heap) sweep(st *CollectStats) {
	for p := 1; p < len(h.pages); p++ {
		pg := &h.pages[p]
		switch pg.kind {
		case slab:
			size := classes[pg.class]
			for off := 0; off+size <= PageWords; off += size {
				a := Addr(p*PageWords + off)
				switch w := h.words[a]; {
				case w&allocated == 0:
				case w&marked != 0:
					h.words[a] &^= marked
				default:
					st.Freed++
					st.FreedWords += 1 + int(w>>lenShift)
					h.freeSlot(p, a)
					pg.nfree++
				}
			}
			if pg.nfree == PageWords/size {
				*pg = page{}
				clear(h.words[p*PageWords : (p+1)*PageWords])
				st.PagesReturned++
			}
		case largeHead:
			a := Addr(p * PageWords)
			if w := h.words[a]; w&marked != 0 {
				h.words[a] &^= marked
				continue
			}
			st.Freed++
			st.FreedWords += 1 + int(h.words[a]>>lenShift)
			n := pg.run
			for i := 0; i < n; i++ {
				h.pages[p+i] = page{}
			}
			clear(h.words[p*PageWords : (p+n)*PageWords])
			st.PagesReturned += n
		}
	}
	for c := range h.partial {
		h.partial[c] = h.partial[c][:0]
	}
	for p := 1; p < len(h.pages); p++ {
		if pg := h.pages[p]; pg.kind == slab && pg.nfree > 0 {
			h.partial[pg.class] = append(h.partial[pg.class], p)
		}
	}
}
