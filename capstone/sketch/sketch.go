// Package sketch holds fixed-memory estimates of a stream: how often each item
// appeared (count-min) and how many distinct items there were (HyperLogLog).
package sketch

import (
	"crypto/sha256"
	"encoding/binary"
	"math"
	"math/bits"
	"slices"
)

const (
	width     = 2048
	depth     = 4
	precision = 12
)

func hashes(item string) [depth]uint64 {
	sum := sha256.Sum256([]byte(item))
	var out [depth]uint64
	for i := range out {
		out[i] = binary.BigEndian.Uint64(sum[8*i:])
	}
	return out
}

// CountMin estimates frequencies; it never undercounts.
type CountMin struct {
	Rows  []uint64 // depth rows of width counters
	Total uint64
}

// NewCountMin returns an empty sketch.
func NewCountMin() *CountMin { return &CountMin{Rows: make([]uint64, width*depth)} }

// Add counts one occurrence.
func (c *CountMin) Add(item string) {
	for row, h := range hashes(item) {
		c.Rows[row*width+int(h%width)]++
	}
	c.Total++
}

// Estimate returns at least the true count of item.
func (c *CountMin) Estimate(item string) uint64 {
	estimate := uint64(math.MaxUint64)
	for row, h := range hashes(item) {
		estimate = min(estimate, c.Rows[row*width+int(h%width)])
	}
	return estimate
}

// Valid reports whether a sketch received from elsewhere has the right shape.
func (c *CountMin) Valid() bool { return c != nil && len(c.Rows) == width*depth }

// Clone returns an independent copy.
func (c *CountMin) Clone() *CountMin { return &CountMin{slices.Clone(c.Rows), c.Total} }

// HyperLogLog estimates a number of distinct items. Merging two gives the
// estimate for the union of their streams.
type HyperLogLog []byte

// NewHyperLogLog returns an empty estimator, accurate to about 1.6%.
func NewHyperLogLog() HyperLogLog { return make(HyperLogLog, 1<<precision) }

// Add records an item.
func (h HyperLogLog) Add(item string) {
	value := hashes(item)[0]
	index := value >> (64 - precision)
	rank := byte(bits.LeadingZeros64(value<<precision|1<<(precision-1)) + 1)
	h[index] = max(h[index], rank)
}

// Merge folds other into h.
func (h HyperLogLog) Merge(other HyperLogLog) {
	for i := range min(len(h), len(other)) {
		h[i] = max(h[i], other[i])
	}
}

// Count returns the estimate.
func (h HyperLogLog) Count() uint64 {
	m := float64(len(h))
	sum, zeros := 0.0, 0
	for _, r := range h {
		sum += math.Pow(2, -float64(r))
		if r == 0 {
			zeros++
		}
	}
	estimate := 0.7213 / (1 + 1.079/m) * m * m / sum
	if estimate <= 2.5*m && zeros > 0 { // small counts: linear counting
		estimate = m * math.Log(m/float64(zeros))
	}
	return uint64(math.Round(estimate))
}
