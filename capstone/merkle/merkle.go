// Package merkle builds a hash tree over a fixed number of buckets, so that two
// replicas can find the buckets that differ by exchanging a few hashes.
package merkle

import (
	"crypto/sha256"
	"encoding/binary"
	"maps"
	"slices"
)

// Buckets is the number of leaves, a power of two.
const Buckets = 256

// Hash is one node of the tree.
type Hash = [sha256.Size]byte

// Tree is stored as an array: node i has children 2i and 2i+1, the root is 1,
// and leaf b is node Buckets+b.
type Tree [2 * Buckets]Hash

// Bucket says which leaf a key belongs to.
func Bucket(key string) int {
	sum := sha256.Sum256([]byte(key))
	return int(binary.BigEndian.Uint16(sum[:]) % Buckets)
}

// Build hashes a set of keys, each with the digest of its value.
func Build(digests map[string]Hash) *Tree {
	var leaves [Buckets][]byte
	for _, key := range slices.Sorted(maps.Keys(digests)) {
		b, digest := Bucket(key), digests[key]
		leaves[b] = binary.AppendUvarint(leaves[b], uint64(len(key)))
		leaves[b] = append(append(leaves[b], key...), digest[:]...)
	}
	t := &Tree{}
	for b, data := range leaves {
		t[Buckets+b] = sha256.Sum256(data)
	}
	for i := Buckets - 1; i > 0; i-- {
		t[i] = sha256.Sum256(append(append([]byte{1}, t[2*i][:]...), t[2*i+1][:]...))
	}
	return t
}

// Diff finds the differing buckets. remote returns the other tree's hashes for
// the given nodes; it is called once per level, only below differing nodes.
func (t *Tree) Diff(remote func(nodes []int) ([]Hash, error)) ([]int, error) {
	var buckets []int
	for frontier := []int{1}; len(frontier) > 0; {
		hashes, err := remote(frontier)
		if err != nil {
			return nil, err
		}
		var next []int
		for i, node := range frontier {
			switch {
			case i >= len(hashes) || hashes[i] == t[node]:
			case node >= Buckets:
				buckets = append(buckets, node-Buckets)
			default:
				next = append(next, 2*node, 2*node+1)
			}
		}
		frontier = next
	}
	return buckets, nil
}
