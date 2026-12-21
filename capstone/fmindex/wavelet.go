package fmindex

// A Wavelet is a sequence of bytes that answers, without being unpacked, what
// the byte at position i is (Access), how many times byte c occurs before i
// (Rank), and where its k-th occurrence is (Select). It is the wavelet matrix,
// the form of the wavelet tree that needs no pointers: one bit vector for each
// of the eight bits of a byte, from the top. At each level the sequence is
// sorted stably by that bit, zeros first, so that the bytes with one prefix
// stay together and a rank is a walk down the levels.
type Wavelet struct {
	n      int
	levels [8]*BitVector
	zeros  [8]int // zeros in each level, where its ones begin in the next
	start  [256]int
}

// NewWavelet builds the structure for seq.
func NewWavelet(seq []byte) *Wavelet {
	w := &Wavelet{n: len(seq)}
	cur := append([]byte(nil), seq...)
	next := make([]byte, len(cur))
	for l := 0; l < 8; l++ {
		shift := 7 - l
		b := NewBitBuilder(len(cur))
		z := 0
		for i, c := range cur {
			if c>>shift&1 == 0 {
				z++
			} else {
				b.Set(i)
			}
		}
		w.levels[l] = b.Build()
		w.zeros[l] = z
		zi, oi := 0, z
		for _, c := range cur {
			if c>>shift&1 == 0 {
				next[zi] = c
				zi++
			} else {
				next[oi] = c
				oi++
			}
		}
		cur, next = next, cur
	}
	// cur is now sorted by the bit-reversed byte; record where each byte begins.
	seen := [256]bool{}
	for i, c := range cur {
		if !seen[c] {
			seen[c] = true
			w.start[c] = i
		}
	}
	return w
}

// Len is the length of the sequence.
func (w *Wavelet) Len() int { return w.n }

// Access returns the byte at position i.
func (w *Wavelet) Access(i int) byte {
	if i < 0 || i >= w.n {
		panic("fmindex: position out of range")
	}
	var c byte
	for l := 0; l < 8; l++ {
		if w.levels[l].Access(i) {
			c |= 1 << (7 - l)
			i = w.zeros[l] + w.levels[l].Rank1(i)
		} else {
			i = w.levels[l].Rank0(i)
		}
	}
	return c
}

// Rank is the number of times c occurs among the first i bytes.
func (w *Wavelet) Rank(c byte, i int) int {
	if i < 0 || i > w.n {
		panic("fmindex: position out of range")
	}
	lo, hi := 0, i
	for l := 0; l < 8; l++ {
		v := w.levels[l]
		if c>>(7-l)&1 == 1 {
			lo = w.zeros[l] + v.Rank1(lo)
			hi = w.zeros[l] + v.Rank1(hi)
		} else {
			lo, hi = v.Rank0(lo), v.Rank0(hi)
		}
	}
	return hi - lo
}

// Select returns the position of the k-th occurrence of c, counting from zero,
// or -1 if c occurs no more than k times.
func (w *Wavelet) Select(c byte, k int) int {
	if k < 0 || k >= w.Rank(c, w.n) {
		return -1
	}
	// Position k within the run of c at the bottom, then climb back up.
	pos := w.start[c] + k
	for l := 7; l >= 0; l-- {
		v := w.levels[l]
		if c>>(7-l)&1 == 1 {
			pos = v.Select1(pos - w.zeros[l])
		} else {
			pos = v.Select0(pos)
		}
	}
	return pos
}

// Bytes is the memory the structure uses.
func (w *Wavelet) Bytes() int {
	t := len(w.start) * 8
	for _, v := range w.levels {
		t += v.Bytes()
	}
	return t
}
