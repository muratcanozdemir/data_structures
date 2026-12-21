// Package fmindex finds every place a pattern occurs in a text without
// scanning the text, and keeps the text itself in no more room than the index
// takes (Ferragina and Manzini, 2000). It is built from three parts that are
// useful alone: a [BitVector] that counts ones up to any position, a [Wavelet]
// that does the same for the bytes of a sequence, and [SuffixArray], the sorted
// list of a text's suffixes.
//
// The index is the Burrows-Wheeler transform of the text (the byte before each
// suffix, in suffix order) held in a wavelet matrix. The transform groups equal
// contexts together, so that matching a pattern backwards, one byte at a time,
// narrows a range of suffixes with two rank calls per byte. The count of
// matches is the width of the final range. Their positions are found by
// following the transform back to a suffix whose position was kept, and text
// can be read back the same way, so the original text is not needed.
package fmindex

import (
	"errors"
	"sort"

	"github.com/muratcanozdemir/data_structures/capstone/gobs"
	"github.com/muratcanozdemir/data_structures/capstone/telemetry"
)

// DefaultSampleRate is how often a text position is remembered: one in 32.
const DefaultSampleRate = 32

// An Index answers questions about one text. It is safe for concurrent reads.
type Index struct {
	n      int
	rate   int
	bwt    *Wavelet
	dollar int      // the row whose transform byte is the end of the text
	c      [257]int // c[b]: rows that start with a byte below b, the sentinel row included
	marked *BitVector
	sa     []int32 // text positions of the marked rows, in row order
	isa    []int32 // rows of the suffixes that start at 0, rate, 2*rate, ...
}

// Build indexes text. Every n-th text position is remembered, with n =
// sampleRate, or [DefaultSampleRate] if it is not above zero: a larger number
// makes a smaller index and slower [Index.Locate] and [Index.Extract].
func Build(text []byte, sampleRate int) *Index {
	if sampleRate <= 0 {
		sampleRate = DefaultSampleRate
	}
	n := len(text)
	sa := SuffixArray(text)
	x := &Index{n: n, rate: sampleRate}
	// Row 0 is the empty suffix (the sentinel); row r+1 is suffix sa[r].
	bwt := make([]byte, n+1)
	for r := 0; r <= n; r++ {
		p := n // row 0 is the empty suffix, which starts at the end
		if r > 0 {
			p = int(sa[r-1])
		}
		if p == 0 {
			x.dollar = r // preceded by the sentinel: there is no byte there
		} else {
			bwt[r] = text[p-1]
		}
	}
	x.bwt = NewWavelet(bwt)
	var freq [256]int
	for _, b := range text {
		freq[b]++
	}
	x.c[0] = 1
	for b := 0; b < 256; b++ {
		x.c[b+1] = x.c[b] + freq[b]
	}
	mark := NewBitBuilder(n + 1)
	x.isa = make([]int32, n/sampleRate+1)
	for r := 1; r <= n; r++ {
		p := int(sa[r-1])
		if p%sampleRate == 0 {
			mark.Set(r)
			x.sa = append(x.sa, int32(p))
			x.isa[p/sampleRate] = int32(r)
		}
	}
	// Row 0 stands for position n, which is never a multiple of the rate unless
	// n is; either way it is handled apart.
	if n%sampleRate == 0 {
		x.isa[n/sampleRate] = 0
	}
	x.marked = mark.Build()
	return x
}

// Len is the length of the indexed text.
func (x *Index) Len() int { return x.n }

// rank counts the occurrences of b among the first i bytes of the transform.
func (x *Index) rank(b byte, i int) int {
	r := x.bwt.Rank(b, i)
	if b == 0 && x.dollar < i {
		r-- // the stand-in for the end of the text is not a zero byte
	}
	return r
}

// ANCHOR: backward
// lf maps a row to the row of the suffix that begins one byte earlier.
func (x *Index) lf(row int) int {
	if row == x.dollar {
		return 0
	}
	b := x.bwt.Access(row)
	return x.c[b] + x.rank(b, row)
}

// search narrows the rows to those whose suffix begins with pattern: [lo, hi).
func (x *Index) search(pattern []byte) (lo, hi int) {
	lo, hi = 0, x.n+1
	for i := len(pattern) - 1; i >= 0 && lo < hi; i-- {
		b := pattern[i]
		lo = x.c[b] + x.rank(b, lo)
		hi = x.c[b] + x.rank(b, hi)
	}
	return lo, hi
}

// ANCHOR_END: backward

// Count is the number of places pattern occurs, overlaps included. The empty
// pattern occurs at every position, and past the end: Len()+1 places.
func (x *Index) Count(pattern []byte) int {
	queries.Inc("count")
	lo, hi := x.search(pattern)
	return hi - lo
}

// Locate returns the positions at which pattern occurs, in increasing order.
func (x *Index) Locate(pattern []byte) []int {
	queries.Inc("locate")
	lo, hi := x.search(pattern)
	out := make([]int, 0, hi-lo)
	for r := lo; r < hi; r++ {
		out = append(out, x.position(r))
	}
	sort.Ints(out)
	return out
}

// position walks back from a row to a remembered one.
func (x *Index) position(row int) int {
	steps := 0
	for !x.marked.Access(row) {
		if row == 0 { // the empty suffix, at the end of the text
			return x.n + steps
		}
		row = x.lf(row)
		steps++
	}
	return int(x.sa[x.marked.Rank1(row)]) + steps
}

// Extract returns text[start:end], read out of the index.
func (x *Index) Extract(start, end int) []byte {
	if start < 0 || end > x.n || start > end {
		panic("fmindex: extract out of range")
	}
	queries.Inc("extract")
	if start == end {
		return []byte{}
	}
	// Begin at the first remembered suffix at or after end, and walk back.
	p := (end + x.rate - 1) / x.rate * x.rate
	row := 0
	if p < x.n {
		row = int(x.isa[p/x.rate])
	} else {
		p = x.n
	}
	out := make([]byte, end-start)
	for q := p; q > start; q-- { // the row's transform byte is text[q-1]
		b := x.bwt.Access(row)
		if q <= end {
			out[q-1-start] = b
		}
		row = x.lf(row)
	}
	return out
}

// Bytes is the memory the index uses.
func (x *Index) Bytes() int {
	return x.bwt.Bytes() + x.marked.Bytes() + len(x.sa)*4 + len(x.isa)*4 + len(x.c)*8
}

// snapshot is what Marshal writes: the transform and the samples. The bit
// vectors' counts are worked out again on loading.
type snapshot struct {
	N, Rate, Dollar int
	BWT             []byte
	Marked          []uint64
	SA, ISA         []int32
}

// Marshal encodes the index, to be read back with [Unmarshal].
func (x *Index) Marshal() ([]byte, error) {
	bwt := make([]byte, x.n+1)
	for i := range bwt {
		bwt[i] = x.bwt.Access(i)
	}
	return gobs.Encode(snapshot{x.n, x.rate, x.dollar, bwt, x.marked.words, x.sa, x.isa})
}

// Unmarshal decodes an index written by [Index.Marshal].
func Unmarshal(data []byte) (*Index, error) {
	var s snapshot
	if err := gobs.Decode(data, &s); err != nil {
		return nil, err
	}
	switch {
	case s.Rate <= 0 || s.N < 0 || len(s.BWT) != s.N+1 || s.Dollar < 0 || s.Dollar > s.N:
		return nil, errors.New("fmindex: damaged index")
	case len(s.Marked) != (s.N+1+63)/64 || len(s.ISA) != s.N/s.Rate+1:
		return nil, errors.New("fmindex: damaged index")
	}
	x := &Index{n: s.N, rate: s.Rate, dollar: s.Dollar, sa: s.SA, isa: s.ISA}
	x.marked = fromWords(s.N+1, s.Marked)
	if x.marked.Ones() != len(s.SA) {
		return nil, errors.New("fmindex: damaged index")
	}
	x.bwt = NewWavelet(s.BWT)
	var freq [256]int
	for i, b := range s.BWT {
		if i != s.Dollar {
			freq[b]++
		}
	}
	x.c[0] = 1
	for b := 0; b < 256; b++ {
		x.c[b+1] = x.c[b] + freq[b]
	}
	return x, nil
}

var queries = telemetry.NewCounter("fmindex_queries_total", "Questions put to an index, by kind.", "kind")
