// Package learned has indexes that find a key in a sorted array by predicting
// where it is. A line through a few keys, plotted as position against key,
// says roughly where the next key lies, and a short search around the
// guess finishes the job. Two kinds are here: the PGM-index (Ferragina and
// Vinciguerra, 2020), whose guess is never further off than a bound chosen
// beforehand, and a recursive model index (Kraska and others, 2018), whose
// guess is only measured to be close. A third type, Dynamic, lets the first
// take insertions.
package learned

import (
	"errors"
	"fmt"
	"sort"
)

// A segment is a line that places every key from first up to the next
// segment's first key within err positions of where it is.
type segment struct {
	first uint64  // the smallest key it covers
	slope float64 // positions per unit of key
	start int     // the position of first in the level below
}

func (s segment) predict(key uint64) int {
	// Held below 2^53 so that a key far past the segment cannot overflow the int.
	return s.start + int(min(s.slope*float64(key-s.first), 1<<53))
}

// PGM is a static index over strictly increasing keys.
type PGM struct {
	keys   []uint64
	eps    int
	levels [][]segment // levels[0] covers keys; each next one covers the first keys of the one below; the last has one segment
	errs   []int       // the largest error actually found at each level, at least as large as the guess can be off by
}

// ErrOrder is returned for keys that are not strictly increasing.
var ErrOrder = errors.New("learned: keys must be strictly increasing")

// NewPGM builds the index. Each line is allowed to be off by eps positions
// (at least 1). The keys are not copied.
func NewPGM(keys []uint64, eps int) (*PGM, error) {
	if eps < 1 {
		return nil, fmt.Errorf("learned: eps of %d is less than 1", eps)
	}
	for i := 1; i < len(keys); i++ {
		if keys[i] <= keys[i-1] {
			return nil, fmt.Errorf("%w: %d at %d follows %d", ErrOrder, keys[i], i, keys[i-1])
		}
	}
	p := &PGM{keys: keys, eps: eps}
	if len(keys) == 0 {
		return p, nil
	}
	level := keys
	for {
		segs, worst := fit(level, eps)
		p.levels = append(p.levels, segs)
		p.errs = append(p.errs, worst)
		if len(segs) == 1 {
			return p, nil
		}
		next := make([]uint64, len(segs))
		for i, s := range segs {
			next[i] = s.first
		}
		level = next
	}
}

// fit cuts keys into the fewest segments that a greedy sweep finds, each a
// line through its first point that stays within eps of every point: the cone
// of slopes that still do is narrowed by each new point, and a segment ends
// when the cone is empty (the "shrinking cone" of Chen and others, 2018; the
// PGM paper's own sweep finds the optimum, with a convex hull). It returns
// the segments and the largest error that their predictions really make,
// which can be a unit over eps from rounding.
func fit(keys []uint64, eps int) ([]segment, int) {
	var segs []segment
	for i := 0; i < len(keys); {
		lo, hi := 0.0, inf
		j := i + 1
		for ; j < len(keys); j++ {
			dx, dy := float64(keys[j]-keys[i]), float64(j-i)
			nlo, nhi := max(lo, (dy-float64(eps))/dx), min(hi, (dy+float64(eps))/dx)
			if nlo > nhi { // this point is out of reach of every line that suited the others
				break
			}
			lo, hi = nlo, nhi
		}
		s := segment{first: keys[i], start: i}
		switch {
		case j == i+1:
			s.slope = 0
		case hi == inf:
			s.slope = lo
		default:
			s.slope = (lo + hi) / 2
		}
		segs = append(segs, s)
		i = j
	}
	// Measure, rather than trust, the arithmetic.
	worst := 0
	for k, s := range segs {
		end := len(keys)
		if k+1 < len(segs) {
			end = segs[k+1].start
		}
		for i := s.start; i < end; i++ {
			worst = max(worst, abs(s.predict(keys[i])-i))
		}
	}
	return segs, worst
}

const inf = 1e300

func abs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

// Len is the number of keys.
func (p *PGM) Len() int { return len(p.keys) }

// Segments is the number of lines at each level, from the keys up.
func (p *PGM) Segments() []int {
	out := make([]int, len(p.levels))
	for i, l := range p.levels {
		out[i] = len(l)
	}
	return out
}

// Bytes is what the lines take: 24 bytes each (a key, a slope and a position),
// not counting the keys.
func (p *PGM) Bytes() int {
	n := 0
	for _, l := range p.levels {
		n += len(l) * 24
	}
	return n
}

// Err is the most that any guess is off by, in positions.
func (p *PGM) Err() int {
	m := 0
	for _, e := range p.errs {
		m = max(m, e)
	}
	return m
}

// Search returns the position of the first key that is not below key (the
// length of the keys, if there is none), and whether that key is key. Several
// goroutines may search at once.
func (p *PGM) Search(key uint64) (int, bool) {
	pos, _ := p.lower(key)
	return pos, pos < len(p.keys) && p.keys[pos] == key
}

// Cost is the number of keys, of the array and of the lines above it, that
// Search compares to find key.
func (p *PGM) Cost(key uint64) int { _, n := p.lower(key); return n }

// lower walks down from the one line at the top. At each level, the line says
// where in the level below the last line not above key should be, to within
// the level's error, and the search is for that line only in the window around
// the guess. The guess is held to the line's own span (the lines before and
// after it are not its to predict), which keeps the window honest for keys
// between the last key of one line and the first of the next.
func (p *PGM) lower(key uint64) (pos, cost int) {
	lookups.Inc("pgm")
	defer func() { probes.Add(float64(cost), "pgm") }()
	if len(p.keys) == 0 || key <= p.keys[0] {
		return 0, 1
	}
	idx := 0
	for lv := len(p.levels) - 1; lv >= 0; lv-- {
		segs := p.levels[lv]
		below := len(p.keys)
		if lv > 0 {
			below = len(p.levels[lv-1])
		}
		end := below
		if idx+1 < len(segs) {
			end = segs[idx+1].start
		}
		g := clamp(segs[idx].predict(key), segs[idx].start, end)
		lo, hi := max(0, g-p.errs[lv]-1), min(below, g+p.errs[lv]+2)
		if lv == 0 {
			return lo + sort.Search(hi-lo, func(i int) bool { cost++; return p.keys[lo+i] >= key }), cost
		}
		next := p.levels[lv-1]
		idx = lo + sort.Search(hi-lo, func(i int) bool { cost++; return next[lo+i].first > key }) - 1
	}
	panic("unreachable")
}

func clamp(x, lo, hi int) int { return min(max(x, lo), hi) }

// Ascend calls fn for each key from the first not below from, in order, until
// fn returns false.
func (p *PGM) Ascend(from uint64, fn func(key uint64) bool) {
	pos, _ := p.Search(from)
	for _, k := range p.keys[pos:] {
		if !fn(k) {
			return
		}
	}
}
