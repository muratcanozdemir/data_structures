// Package bloom is a set that may report an item it never saw, but never
// forgets one it did. A filter's bytes can be stored and loaded again, so
// the positions an item maps to must not change.
package bloom

import (
	"hash/fnv"
	"iter"
	"math"
)

// Filter is not safe for concurrent use.
type Filter struct {
	bits   []byte
	hashes int
}

// New returns a filter sized so that after items insertions the chance of a
// false positive is about rate.
func New(items int, rate float64) *Filter {
	bits := math.Ceil(-float64(max(items, 1)) * math.Log(rate) / (math.Ln2 * math.Ln2))
	hashes := int(math.Round(bits / float64(max(items, 1)) * math.Ln2))
	return Load(make([]byte, int(bits)/8+1), max(hashes, 1))
}

// Load returns a filter over bits, which it takes over and may change. To read
// back a stored filter, give the Bytes and the number of hashes it was made
// with. bits must not be empty.
func Load(bits []byte, hashes int) *Filter {
	return &Filter{bits: bits, hashes: hashes}
}

// Bytes returns the filter's bits, for storing. They are not a copy.
func (f *Filter) Bytes() []byte { return f.bits }

// Add inserts item and reports whether it was new. A false answer can be wrong
// at the filter's false positive rate.
func (f *Filter) Add(item string) (added bool) {
	for bit := range f.positions(item) {
		if f.bits[bit/8]&(1<<(bit%8)) == 0 {
			f.bits[bit/8] |= 1 << (bit % 8)
			added = true
		}
	}
	return added
}

// Contains reports whether item may have been added. False is certain.
func (f *Filter) Contains(item string) bool {
	for bit := range f.positions(item) {
		if f.bits[bit/8]&(1<<(bit%8)) == 0 {
			return false
		}
	}
	return true
}

// positions yields the bits that stand for item.
func (f *Filter) positions(item string) iter.Seq[uint64] {
	return func(yield func(uint64) bool) {
		hash := fnv.New64a()
		hash.Write([]byte(item))
		sum := hash.Sum64()
		first, step := sum&0xffffffff, sum>>32|1 // two hashes stand in for many
		for i := range uint64(f.hashes) {
			if !yield((first + i*step) % uint64(len(f.bits)*8)) {
				return
			}
		}
	}
}
