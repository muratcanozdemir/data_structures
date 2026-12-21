package fmindex

import "math/bits"

// A BitVector is a fixed row of bits that answers two questions fast: how many
// ones come before position i (Rank1), and where is the k-th one (Select1).
// Counts of ones are kept for every 512 bits, so a rank adds at most seven
// whole words and one partial word to a stored total, and costs a few percent
// of the vector's own size.
type BitVector struct {
	n     int
	words []uint64
	super []uint32 // ones before each block of wordsPerBlock words
	ones  int
}

const wordsPerBlock = 8

// A BitBuilder collects the ones of a BitVector.
type BitBuilder struct {
	n     int
	words []uint64
}

// NewBitBuilder returns a builder for n bits, all zero.
func NewBitBuilder(n int) *BitBuilder {
	return &BitBuilder{n: n, words: make([]uint64, (n+63)/64)}
}

// Set makes bit i a one.
func (b *BitBuilder) Set(i int) {
	if i < 0 || i >= b.n {
		panic("fmindex: bit out of range")
	}
	b.words[i/64] |= 1 << (i % 64)
}

// Build freezes the bits. The builder must not be used afterwards.
func (b *BitBuilder) Build() *BitVector { return fromWords(b.n, b.words) }

// NewBitVector returns the vector with the given bits.
func NewBitVector(bs []bool) *BitVector {
	b := NewBitBuilder(len(bs))
	for i, v := range bs {
		if v {
			b.Set(i)
		}
	}
	return b.Build()
}

func fromWords(n int, words []uint64) *BitVector {
	v := &BitVector{n: n, words: words}
	v.super = make([]uint32, (len(words)+wordsPerBlock-1)/wordsPerBlock+1)
	total := 0
	for i, w := range words {
		if i%wordsPerBlock == 0 {
			v.super[i/wordsPerBlock] = uint32(total)
		}
		total += bits.OnesCount64(w)
	}
	v.super[len(v.super)-1] = uint32(total)
	v.ones = total
	return v
}

// Len is the number of bits.
func (v *BitVector) Len() int { return v.n }

// Ones is the number of ones.
func (v *BitVector) Ones() int { return v.ones }

// Access returns bit i.
func (v *BitVector) Access(i int) bool {
	if i < 0 || i >= v.n {
		panic("fmindex: bit out of range")
	}
	return v.words[i/64]>>(i%64)&1 == 1
}

// ANCHOR: rank
// Rank1 is the number of ones among the first i bits, for 0 <= i <= Len.
func (v *BitVector) Rank1(i int) int {
	if i < 0 || i > v.n {
		panic("fmindex: rank out of range")
	}
	w := i / 64
	r := int(v.super[w/wordsPerBlock])
	for j := w / wordsPerBlock * wordsPerBlock; j < w; j++ {
		r += bits.OnesCount64(v.words[j])
	}
	if rest := i % 64; rest > 0 {
		r += bits.OnesCount64(v.words[w] & (1<<rest - 1))
	}
	return r
}

// ANCHOR_END: rank

// Rank0 is the number of zeros among the first i bits.
func (v *BitVector) Rank0(i int) int { return i - v.Rank1(i) }

// Select1 returns the position of the k-th one, counting from zero, or -1 if
// there are no more than k ones.
func (v *BitVector) Select1(k int) int {
	if k < 0 || k >= v.ones {
		return -1
	}
	return v.selectIn(k, false)
}

// Select0 returns the position of the k-th zero, counting from zero, or -1.
func (v *BitVector) Select0(k int) int {
	if k < 0 || k >= v.n-v.ones {
		return -1
	}
	return v.selectIn(k, true)
}

// selectIn binary-searches the block totals, then scans the words of one block.
func (v *BitVector) selectIn(k int, zeros bool) int {
	count := func(block int) int { // ones, or zeros, before the block
		c := int(v.super[block])
		if zeros {
			c = block*wordsPerBlock*64 - c
		}
		return c
	}
	lo, hi := 0, len(v.super)-1 // the last block total is the end marker
	for hi-lo > 1 {
		mid := (lo + hi) / 2
		if count(mid) <= k {
			lo = mid
		} else {
			hi = mid
		}
	}
	k -= count(lo)
	for j := lo * wordsPerBlock; j < len(v.words); j++ {
		w := v.words[j]
		if zeros {
			w = ^w
		}
		if c := bits.OnesCount64(w); k >= c {
			k -= c
			continue
		}
		for ; k > 0; k-- {
			w &= w - 1 // drop the lowest one
		}
		return j*64 + bits.TrailingZeros64(w)
	}
	return -1
}

// Bytes is the memory the vector uses.
func (v *BitVector) Bytes() int { return len(v.words)*8 + len(v.super)*4 }
