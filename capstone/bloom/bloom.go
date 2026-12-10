// Package bloom is a set that may report an item it never saw, but never
// forgets one it did.
package bloom

import (
	"hash/fnv"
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
	return &Filter{bits: make([]byte, int(bits)/8+1), hashes: max(hashes, 1)}
}

// Add inserts item and reports whether it was new. A false answer can be wrong
// at the filter's false positive rate.
func (f *Filter) Add(item string) (added bool) {
	hash := fnv.New128a()
	hash.Write([]byte(item))
	sum := hash.Sum(nil)
	var first, step uint64 // two hashes stand in for many
	for i := range 8 {
		first, step = first<<8|uint64(sum[i]), step<<8|uint64(sum[8+i])
	}
	for i := range uint64(f.hashes) {
		bit := (first + i*(step|1)) % uint64(len(f.bits)*8)
		if f.bits[bit/8]&(1<<(bit%8)) == 0 {
			f.bits[bit/8] |= 1 << (bit % 8)
			added = true
		}
	}
	return added
}
