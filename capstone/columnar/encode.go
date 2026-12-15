package columnar

import (
	"slices"
	"sort"
)

// A segment holds one column of one chunk. Integers are stored as they are.
// Text is stored as a sorted dictionary and a code for each row, so the codes
// order like the strings, and every comparison on text becomes one on integers.
// Either kind is run-length encoded when that is smaller.
type segment struct {
	n    int
	text bool
	dict []string // text only, sorted and distinct

	// Without runs, vals has one entry per row. With them, vals[i] repeats
	// until row ends[i]-1, and ends is ascending.
	vals []int64
	ends []int32
	rle  bool

	lo, hi int64 // smallest and largest of vals, the zone map
}

func encodeInts(col []int64) *segment {
	s := &segment{n: len(col)}
	s.pack(col)
	return s
}

func encodeText(col []string) *segment {
	s := &segment{n: len(col), text: true}
	s.dict = slices.Clone(col)
	slices.Sort(s.dict)
	s.dict = slices.Compact(s.dict)
	codes := make([]int64, len(col))
	for i, v := range col {
		codes[i] = int64(sort.SearchStrings(s.dict, v))
	}
	s.pack(codes)
	return s
}

func (s *segment) pack(col []int64) {
	if len(col) == 0 {
		return
	}
	s.lo, s.hi = col[0], col[0]
	runs := 1
	for i, v := range col[1:] {
		s.lo, s.hi = min(s.lo, v), max(s.hi, v)
		if v != col[i] {
			runs++
		}
	}
	// A run costs 12 bytes, a plain value 8.
	if runs*3 >= len(col)*2 {
		s.vals = col
		return
	}
	s.rle = true
	s.vals, s.ends = make([]int64, 0, runs), make([]int32, 0, runs)
	for i, v := range col {
		if i > 0 && v == col[i-1] {
			s.ends[len(s.ends)-1]++
			continue
		}
		s.vals = append(s.vals, v)
		s.ends = append(s.ends, int32(i+1))
	}
}

// at returns the symbol of row i, which a caller scanning should avoid.
func (s *segment) at(i int) int64 {
	if !s.rle {
		return s.vals[i]
	}
	return s.vals[sort.Search(len(s.ends), func(r int) bool { return int(s.ends[r]) > i })]
}

// value turns a symbol back into what was inserted.
func (s *segment) value(sym int64) any {
	if s.text {
		return s.dict[sym]
	}
	return sym
}

// gather copies the symbols of the selected rows, which ascend, into dst.
func (s *segment) gather(sel []int32, dst []int64) []int64 {
	dst = dst[:0]
	if !s.rle {
		for _, i := range sel {
			dst = append(dst, s.vals[i])
		}
		return dst
	}
	run := 0
	for _, i := range sel {
		for s.ends[run] <= i {
			run++
		}
		dst = append(dst, s.vals[run])
	}
	return dst
}

// A test is a comparison of symbols with one constant.
type test struct {
	op string
	k  int64
}

// symbolTest turns a comparison with a value into one on symbols. The second
// result is false when no row can match.
func (s *segment) symbolTest(op string, v any) (test, bool) {
	if !s.text {
		return test{op, v.(int64)}, true
	}
	k := int64(sort.SearchStrings(s.dict, v.(string)))
	exact := int(k) < len(s.dict) && s.dict[k] == v.(string)
	switch op {
	case "=":
		return test{"=", k}, exact
	case "<=": // of the codes below k, plus k itself when the string is there
		if exact {
			return test{"<=", k}, true
		}
		return test{"<", k}, true
	case ">":
		if exact {
			return test{">", k}, true
		}
		return test{">=", k}, true
	}
	return test{op, k}, true // < and >= are the same on codes
}

// mayMatch says whether the zone map leaves any row that could pass.
func (s *segment) mayMatch(t test) bool {
	if s.n == 0 {
		return false
	}
	switch t.op {
	case "=":
		return s.lo <= t.k && t.k <= s.hi
	case "<":
		return s.lo < t.k
	case "<=":
		return s.lo <= t.k
	case ">":
		return s.hi > t.k
	}
	return s.hi >= t.k
}

func pass(op string, v, k int64) bool {
	switch op {
	case "=":
		return v == k
	case "<":
		return v < k
	case "<=":
		return v <= k
	case ">":
		return v > k
	}
	return v >= k
}

// filter keeps the selected rows that pass t, writing into sel itself.
func (s *segment) filter(t test, sel []int32) []int32 {
	out := sel[:0]
	if s.rle {
		// One test for each run, however long.
		run, end, ok := 0, int32(0), false
		for _, i := range sel {
			if i >= end {
				for s.ends[run] <= i {
					run++
				}
				end, ok = s.ends[run], pass(t.op, s.vals[run], t.k)
			}
			if ok {
				out = append(out, i)
			}
		}
		return out
	}
	// A loop for each operator, so the test is not a call for each row.
	vals, k := s.vals, t.k
	switch t.op {
	case "=":
		for _, i := range sel {
			if vals[i] == k {
				out = append(out, i)
			}
		}
	case "<":
		for _, i := range sel {
			if vals[i] < k {
				out = append(out, i)
			}
		}
	case "<=":
		for _, i := range sel {
			if vals[i] <= k {
				out = append(out, i)
			}
		}
	case ">":
		for _, i := range sel {
			if vals[i] > k {
				out = append(out, i)
			}
		}
	default:
		for _, i := range sel {
			if vals[i] >= k {
				out = append(out, i)
			}
		}
	}
	return out
}

// size is roughly what the segment takes in memory, in bytes.
func (s *segment) size() int {
	n := 8*len(s.vals) + 4*len(s.ends)
	for _, d := range s.dict {
		n += len(d) + 16
	}
	return n
}
