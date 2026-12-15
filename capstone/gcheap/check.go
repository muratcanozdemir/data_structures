package gcheap

import "fmt"

// Check verifies everything the heap promises about itself and returns the
// first violation as an ErrCorrupt. It reads the arena directly, trusting
// nothing it keeps in Go memory: free lists, counts, poison, pointers, marks.
func (h *Heap) Check() error {
	bad := func(format string, args ...any) error {
		return fmt.Errorf("%w: %s", ErrCorrupt, fmt.Sprintf(format, args...))
	}
	for p := 1; p < len(h.pages); p++ {
		pg := h.pages[p]
		base := p * PageWords
		switch pg.kind {
		case free:
			for i := 0; i < PageWords; i++ {
				if h.words[base+i] != 0 {
					return bad("free page %d has a word written at %d", p, i)
				}
			}
		case largeTail:
			if p == 1 || h.pages[p-1].kind != largeHead && h.pages[p-1].kind != largeTail {
				return bad("page %d continues nothing", p)
			}
		case largeHead:
			if pg.run < 1 || p+pg.run > len(h.pages) {
				return bad("run at page %d has length %d", p, pg.run)
			}
			for i := 1; i < pg.run; i++ {
				if h.pages[p+i].kind != largeTail {
					return bad("run at page %d is cut short at %d", p, i)
				}
			}
			if h.words[base]&allocated == 0 {
				return bad("large object at page %d is not marked allocated", p)
			}
			if n := int(h.words[base] >> lenShift); (n+1+PageWords-1)/PageWords != pg.run {
				return bad("large object at page %d has %d slots in %d pages", p, n, pg.run)
			}
		case slab:
			size := classes[pg.class]
			slots := PageWords / size
			listed := 0
			for a := pg.head; a != 0; a = Addr(h.words[a+1]) {
				if int(a)/PageWords != p || int(a)%PageWords%size != 0 || listed > slots {
					return bad("slab %d free list leaves the page or loops at %d", p, a)
				}
				if h.words[a] != 0 {
					return bad("slab %d lists %d as free but it has a header", p, a)
				}
				for i := 2; i < size; i++ {
					if h.words[int(a)+i] != poison {
						return bad("write after free: word %d of free slot %d", i, a)
					}
				}
				listed++
			}
			if listed != pg.nfree {
				return bad("slab %d counts %d free slots but lists %d", p, pg.nfree, listed)
			}
			used := 0
			for off := 0; off+size <= PageWords; off += size {
				if h.words[base+off]&allocated != 0 {
					used++
				}
			}
			if used+listed != slots {
				return bad("slab %d has %d used and %d free of %d slots", p, used, listed, slots)
			}
		}
	}
	for c, list := range h.partial {
		for _, p := range list {
			if p >= len(h.pages) || h.pages[p].kind != slab || h.pages[p].class != c {
				return bad("partial list %d holds page %d", c, p)
			}
		}
	}
	var err error
	h.each(func(_ int, a Addr) {
		if err != nil {
			return
		}
		if h.words[a]&marked != 0 {
			err = bad("object %d is marked outside a collection", a)
			return
		}
		n := int(h.words[a] >> lenShift)
		for i := 0; i < n; i++ {
			if w := h.words[int(a)+1+i]; IsPtr(w) && w != 0 {
				if _, e := h.object(AsAddr(w)); e != nil {
					err = bad("object %d slot %d points at %d, which is not an object", a, i, AsAddr(w))
					return
				}
			}
		}
	})
	return err
}
