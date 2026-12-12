// Package erasure is a Reed-Solomon erasure code: it turns data into k+m
// shards, any k of which give the data back.
package erasure

import (
	"errors"
	"fmt"
	"slices"
)

// ANCHOR: code

// Code is safe for concurrent use.
type Code struct {
	k, m int
	// rows[i] says how shard i is made from the k data shards. The first k
	// rows are the identity, so data shards are the data itself. The rest are
	// a Cauchy matrix, every square part of which is invertible, which is what
	// makes any k rows enough.
	rows [][]byte
}

// New makes a code with k data and m parity shards.
func New(k, m int) (*Code, error) {
	if k < 1 || m < 0 || k+m > 256 {
		return nil, fmt.Errorf("erasure: cannot make %d+%d shards", k, m)
	}
	c := &Code{k: k, m: m}
	for i := range k + m {
		row := make([]byte, k)
		if i < k {
			row[i] = 1
		} else {
			for j := range row {
				row[j] = inverse(byte(i) ^ byte(j)) // never zero, since i >= k > j
			}
		}
		c.rows = append(c.rows, row)
	}
	return c, nil
}

// Shards is how many shards there are in all.
func (c *Code) Shards() int { return c.k + c.m }

// ShardSize is the length of each shard of data this long.
func (c *Code) ShardSize(length int) int { return (length + c.k - 1) / c.k }

// Encode splits data into k shards, padding the last with zeros, and adds m
// parity shards.
func (c *Code) Encode(data []byte) [][]byte {
	size := c.ShardSize(len(data))
	padded := make([]byte, size*c.k)
	copy(padded, data)
	shards := make([][]byte, c.k+c.m)
	for i := range shards {
		if i < c.k {
			shards[i] = padded[i*size : (i+1)*size]
			continue
		}
		shards[i] = make([]byte, size)
		for j, coefficient := range c.rows[i] {
			addMul(shards[i], shards[j], coefficient)
		}
	}
	return shards
}

// ANCHOR_END: code

// ErrTooFew means fewer than k shards are left, so the data is lost.
var ErrTooFew = errors.New("erasure: too few shards")

// ANCHOR: reconstruct

// Reconstruct fills in the missing shards, which are the nil ones. It cannot
// tell a damaged shard from a good one: check them first, and pass nil for any
// that fails.
func (c *Code) Reconstruct(shards [][]byte) error {
	if len(shards) != c.k+c.m {
		return errors.New("erasure: wrong number of shards")
	}
	var have []int
	size := -1
	for i, s := range shards {
		if s == nil {
			continue
		}
		if size >= 0 && len(s) != size {
			return errors.New("erasure: shards differ in length")
		}
		size = len(s)
		have = append(have, i)
	}
	if len(have) < c.k {
		return ErrTooFew
	}
	have = have[:c.k]

	// The shards present are some k rows times the data, so the data is the
	// inverse of those rows times the shards.
	matrix := make([][]byte, c.k)
	for i, shard := range have {
		matrix[i] = slices.Clone(c.rows[shard])
	}
	back := invert(matrix)
	data := make([][]byte, c.k)
	for j := range data {
		if shards[j] != nil {
			data[j] = shards[j]
			continue
		}
		data[j] = make([]byte, size)
		for i, shard := range have {
			addMul(data[j], shards[shard], back[j][i])
		}
	}
	for i := range shards {
		if shards[i] != nil {
			continue
		}
		shards[i] = make([]byte, size)
		for j, coefficient := range c.rows[i] {
			addMul(shards[i], data[j], coefficient)
		}
	}
	return nil
}

// ANCHOR_END: reconstruct

// Join puts the data shards back into data of the given length.
func (c *Code) Join(shards [][]byte, length int) []byte {
	out := make([]byte, 0, length)
	for _, s := range shards[:c.k] {
		out = append(out, s...)
	}
	return out[:length]
}

// invert uses Gauss-Jordan elimination. The matrix must be invertible, which
// any k rows of a code are.
func invert(m [][]byte) [][]byte {
	n := len(m)
	out := make([][]byte, n)
	for i := range out {
		out[i] = make([]byte, n)
		out[i][i] = 1
	}
	for col := range n {
		pivot := col
		for m[pivot][col] == 0 {
			pivot++
		}
		m[col], m[pivot] = m[pivot], m[col]
		out[col], out[pivot] = out[pivot], out[col]
		scale := inverse(m[col][col])
		for j := range n {
			m[col][j], out[col][j] = mul(m[col][j], scale), mul(out[col][j], scale)
		}
		for row := range n {
			if factor := m[row][col]; row != col && factor != 0 {
				addMul(m[row], m[col], factor)
				addMul(out[row], out[col], factor)
			}
		}
	}
	return out
}
