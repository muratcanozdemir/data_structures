// Package mlog is an append-only Merkle tree, with the hashing and proofs of
// Certificate Transparency (RFC 6962 and RFC 9162). A log of n entries has one
// root hash. It can show that an entry is under a root, and that one root only
// added to an earlier one, each with about log2(n) hashes.
package mlog

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"math/bits"
)

// Hash is one node of the tree.
type Hash [sha256.Size]byte

// MarshalText writes the hash in hexadecimal.
func (h Hash) MarshalText() ([]byte, error) { return []byte(hex.EncodeToString(h[:])), nil }

// UnmarshalText reads what MarshalText wrote.
func (h *Hash) UnmarshalText(text []byte) error {
	if len(text) != 2*len(h) {
		return errors.New("a hash is 64 hexadecimal digits")
	}
	_, err := hex.Decode(h[:], text)
	return err
}

// ANCHOR: hashing

// The prefixes keep a leaf from being passed off as an inner node.
func LeafHash(data []byte) Hash { return sha256.Sum256(append([]byte{0}, data...)) }

func nodeHash(left, right Hash) Hash {
	return sha256.Sum256(append(append([]byte{1}, left[:]...), right[:]...))
}

// EmptyRoot is the root of a log with no entries.
func EmptyRoot() Hash { return sha256.Sum256(nil) }

// ANCHOR_END: hashing

// Tree keeps the hash of every complete subtree: levels[h][i] covers the 2^h
// leaves from i*2^h. Appending never changes one, so each is computed once.
type Tree struct{ levels [][]Hash }

// Size is the number of entries.
func (t *Tree) Size() uint64 {
	if len(t.levels) == 0 {
		return 0
	}
	return uint64(len(t.levels[0]))
}

// Append adds an entry.
func (t *Tree) Append(data []byte) {
	h := LeafHash(data)
	for level := 0; ; level++ {
		if level == len(t.levels) {
			t.levels = append(t.levels, nil)
		}
		t.levels[level] = append(t.levels[level], h)
		n := len(t.levels[level])
		if n%2 == 1 {
			return
		}
		h = nodeHash(t.levels[level][n-2], h)
	}
}

// split is the largest power of two below n, which is at least 2.
func split(n uint64) uint64 { return 1 << (bits.Len64(n-1) - 1) }

// ANCHOR: root

// hash covers the leaves in [start, end), which must not be empty. The left
// child of a node is always complete, so only the right edge is recomputed.
func (t *Tree) hash(start, end uint64) Hash {
	n := end - start
	if n&(n-1) == 0 && start%n == 0 {
		return t.levels[bits.TrailingZeros64(n)][start/n]
	}
	k := split(n)
	return nodeHash(t.hash(start, start+k), t.hash(start+k, end))
}

// Root is the root of the first n entries; n must not exceed Size.
func (t *Tree) Root(n uint64) Hash {
	if n == 0 {
		return EmptyRoot()
	}
	return t.hash(0, n)
}

// ANCHOR_END: root

// ANCHOR: prove

// Inclusion proves that entry index is under Root(n): the siblings on its path,
// lowest first. It needs index < n <= Size.
func (t *Tree) Inclusion(index, n uint64) []Hash {
	var path func(start, end uint64) []Hash
	path = func(start, end uint64) []Hash {
		if end-start == 1 {
			return nil
		}
		mid := start + split(end-start)
		if index < mid {
			return append(path(start, mid), t.hash(mid, end))
		}
		return append(path(mid, end), t.hash(start, mid))
	}
	return path(0, n)
}

// Consistency proves that Root(n) only appends to Root(m). It needs
// m <= n <= Size, and is empty when m is 0 or n.
func (t *Tree) Consistency(m, n uint64) []Hash {
	if m == 0 || m == n {
		return nil
	}
	// known says the verifier already has the hash of this subtree.
	var proof func(start, end uint64, known bool) []Hash
	proof = func(start, end uint64, known bool) []Hash {
		if end == m {
			if known {
				return nil
			}
			return []Hash{t.hash(start, end)}
		}
		mid := start + split(end-start)
		if m <= mid {
			return append(proof(start, mid, known), t.hash(mid, end))
		}
		return append(proof(mid, end, false), t.hash(start, mid))
	}
	return proof(0, n, true)
}

// ANCHOR_END: prove

// ANCHOR: verify

// VerifyInclusion checks that the entry with this leaf hash is at index in the
// log of n entries with this root.
func VerifyInclusion(leaf Hash, index, n uint64, proof []Hash, root Hash) bool {
	if index >= n {
		return false
	}
	// node and last are the positions of our node and of the rightmost one.
	node, last, h := index, n-1, leaf
	for _, sibling := range proof {
		if last == 0 {
			return false
		}
		if node&1 == 1 || node == last {
			h = nodeHash(sibling, h)
			// A rightmost node with no sibling rises until it has one.
			for node&1 == 0 && node != 0 {
				node, last = node>>1, last>>1
			}
		} else {
			h = nodeHash(h, sibling)
		}
		node, last = node>>1, last>>1
	}
	return last == 0 && h == root
}

// VerifyConsistency checks that the log of n entries with root newRoot starts
// with the log of m entries with root oldRoot.
func VerifyConsistency(m, n uint64, proof []Hash, oldRoot, newRoot Hash) bool {
	switch {
	case m > n:
		return false
	case m == n:
		return len(proof) == 0 && oldRoot == newRoot
	case m == 0:
		return len(proof) == 0 && oldRoot == EmptyRoot()
	case len(proof) == 0:
		return false
	}
	if m&(m-1) == 0 {
		proof = append([]Hash{oldRoot}, proof...)
	}
	node, last := m-1, n-1
	for node&1 == 1 {
		node, last = node>>1, last>>1
	}
	// One walk rebuilds both roots from the same hashes.
	before, after := proof[0], proof[0]
	for _, sibling := range proof[1:] {
		if last == 0 {
			return false
		}
		if node&1 == 1 || node == last {
			before, after = nodeHash(sibling, before), nodeHash(sibling, after)
			for node&1 == 0 && node != 0 {
				node, last = node>>1, last>>1
			}
		} else {
			after = nodeHash(after, sibling) // entries newer than the old log
		}
		node, last = node>>1, last>>1
	}
	return last == 0 && before == oldRoot && after == newRoot
}

// ANCHOR_END: verify
