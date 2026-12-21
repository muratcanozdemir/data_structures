package oblivious

import (
	"math/bits"
	"slices"
)

// PMA is a packed-memory array (Itai, Konheim and Rodeh, 1981; Bender and
// others, 2000): an ordered set kept in an array with gaps spread through it,
// so that a key can be added in the middle without moving all that follow, and
// the set is still a run of neighbours in memory that a scan reads a block at a
// time.
//
// The array is cut in segments of about log2 of its size, and the segments are
// the leaves of an imagined binary tree. A window (a node of the tree) may be
// no fuller than an upper bound that falls from 1 at a leaf to 3/4 at the root,
// and no emptier than a lower bound that rises from 1/8 to 1/4. A change that
// breaks a window's bound is mended by spreading the elements of the nearest
// window above that is within its bounds evenly over it; if the root has no
// room the array doubles, and if it is too empty it halves.
// Not safe for concurrent use.
type PMA struct {
	slots  []uint64
	used   []bool
	n      int
	seg    int // slots in a segment
	levels int // levels above the segments: the root's window is seg<<levels slots
	moves  int
}

const minCap = 16

// NewPMA returns an empty set.
func NewPMA() *PMA {
	p := &PMA{}
	p.init(minCap)
	return p
}

func (p *PMA) init(capacity int) {
	p.slots, p.used = make([]uint64, capacity), make([]bool, capacity)
	m := bits.Len(uint(capacity)) - 1
	p.seg = 1 << bits.Len(uint(m-1))
	p.levels = bits.Len(uint(capacity/p.seg)) - 1
}

func (p *PMA) upper(level int) float64 {
	return 1 - 0.25*float64(level)/float64(p.levels)
}

func (p *PMA) lower(level int) float64 {
	return 0.125 + 0.125*float64(level)/float64(p.levels)
}

// Len is the number of keys.
func (p *PMA) Len() int { return p.n }

// Cap is the number of slots, gaps and all.
func (p *PMA) Cap() int { return len(p.slots) }

// Moves is the number of keys written so far to make room or to give it back.
func (p *PMA) Moves() int { return p.moves }

// successor is the slot of the first key not below k, or Cap if there is none.
// It halves the slots, and where it lands on a gap it goes right to the next key.
func (p *PMA) successor(k uint64, c *Cache) int {
	lo, hi := 0, len(p.slots)
	for lo < hi {
		mid := int(uint(lo+hi) >> 1)
		j := mid
		for ; j < hi && !p.used[j]; j++ {
			c.Touch(j)
		}
		if j == hi {
			hi = mid
			continue
		}
		c.Touch(j)
		if p.slots[j] >= k {
			hi = mid
		} else {
			lo = j + 1
		}
	}
	for ; lo < len(p.slots) && !p.used[lo]; lo++ {
		c.Touch(lo)
	}
	if lo < len(p.slots) {
		c.Touch(lo)
	}
	return lo
}

// Contains says whether k is in the set. The slots it reads are read through c, which may be nil.
func (p *PMA) Contains(k uint64, c *Cache) bool {
	s := p.successor(k, c)
	return s < len(p.slots) && p.slots[s] == k
}

// Ascend calls fn on the keys from the first not below from, in order, until fn says false.
func (p *PMA) Ascend(from uint64, fn func(uint64) bool, c *Cache) {
	for i := p.successor(from, c); i < len(p.slots); i++ {
		c.Touch(i)
		if p.used[i] && !fn(p.slots[i]) {
			return
		}
	}
}

// Insert adds k, and says whether it was not there.
func (p *PMA) Insert(k uint64) bool {
	s := p.successor(k, nil)
	if s < len(p.slots) && p.slots[s] == k {
		return false
	}
	// The key goes in the segment of the one before it, or of the one after if
	// there is none before, or in the first if there are none.
	at := 0
	if pred := p.before(s); pred >= 0 {
		at = pred
	} else if s < len(p.slots) {
		at = s
	}
	p.n++
	if float64(p.n) > p.upper(p.levels)*float64(len(p.slots)) {
		p.resize(2*len(p.slots), &k)
		return true
	}
	seg := at / p.seg
	for level := 0; ; level++ {
		w0, width := p.window(seg, level)
		if float64(p.count(w0, width)+1) <= p.upper(level)*float64(width) {
			p.spread(w0, width, &k)
			return true
		}
	}
}

// Delete removes k, and says whether it was there.
func (p *PMA) Delete(k uint64) bool {
	s := p.successor(k, nil)
	if s == len(p.slots) || p.slots[s] != k {
		return false
	}
	p.used[s] = false
	p.n--
	// The root is too empty: halve for as long as it is.
	capacity := len(p.slots)
	for capacity > minCap && float64(p.n) < p.lower(p.levels)*float64(capacity) {
		capacity /= 2
	}
	if capacity != len(p.slots) {
		p.resize(capacity, nil)
		return true
	}
	seg := s / p.seg
	for level := 0; ; level++ {
		w0, width := p.window(seg, level)
		if level == p.levels || float64(p.count(w0, width)) >= p.lower(level)*float64(width) {
			if level > 0 {
				p.spread(w0, width, nil)
			}
			return true
		}
	}
}

// before is the slot of the last key before slot s, or -1.
func (p *PMA) before(s int) int {
	for s--; s >= 0 && !p.used[s]; s-- {
	}
	return s
}

// window is the window of the given level that has the segment in it: where
// it starts and how wide it is.
func (p *PMA) window(seg, level int) (start, width int) {
	width = p.seg << level
	return seg * p.seg / width * width, width
}

func (p *PMA) count(start, width int) (n int) {
	for _, u := range p.used[start : start+width] {
		if u {
			n++
		}
	}
	return n
}

// gather returns the keys of a window in order, with extra among them.
func (p *PMA) gather(start, width int, extra *uint64) []uint64 {
	keys := make([]uint64, 0, p.count(start, width)+1)
	for i := start; i < start+width; i++ {
		if p.used[i] {
			keys = append(keys, p.slots[i])
		}
	}
	if extra != nil {
		at, _ := slices.BinarySearch(keys, *extra)
		keys = slices.Insert(keys, at, *extra)
	}
	return keys
}

// spread writes the window's keys, and extra among them, evenly over it.
func (p *PMA) spread(start, width int, extra *uint64) {
	keys := p.gather(start, width, extra)
	clear(p.used[start : start+width])
	for i, key := range keys {
		at := start + i*width/len(keys)
		p.slots[at], p.used[at] = key, true
	}
	p.moves += len(keys)
	moves.Add(float64(len(keys)))
	rebalances.Inc()
}

// resize makes the array capacity slots wide, with the keys, and extra among
// them, spread evenly over it.
func (p *PMA) resize(capacity int, extra *uint64) {
	keys := p.gather(0, len(p.slots), extra)
	p.init(capacity)
	for i, key := range keys {
		at := i * capacity / len(keys)
		p.slots[at], p.used[at] = key, true
	}
	p.moves += len(keys)
	moves.Add(float64(len(keys)))
	resizes.Inc()
}
