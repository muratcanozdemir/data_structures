package mlog

import (
	"encoding/hex"
	"fmt"
	"slices"
	"testing"
)

// The roots of the Certificate Transparency reference tests.
func TestKnownRoots(t *testing.T) {
	var tree Tree
	for _, entry := range []string{"", "00", "10", "2021", "3031", "40414243",
		"5051525354555657", "606162636465666768696a6b6c6d6e6f"} {
		data, _ := hex.DecodeString(entry)
		tree.Append(data)
	}
	for n, want := range map[uint64]string{
		1: "6e340b9cffb37a989ca544e6bb780a2c78901d3fb33738768511a30617afa01d",
		8: "5dc9da79a70659a9ad559cb701ded9a2ab9d823aad2f4960cfe370eff4604328",
	} {
		if got := tree.Root(n); hex.EncodeToString(got[:]) != want {
			t.Errorf("root of %d = %x, want %s", n, got, want)
		}
	}
}

func entry(i uint64) []byte { return fmt.Appendf(nil, "entry %d", i) }

func grow(n uint64) *Tree {
	tree := &Tree{}
	for i := range n {
		tree.Append(entry(i))
	}
	return tree
}

// damaged yields every proof one step away from the right one.
func damaged(proof []Hash) [][]Hash {
	out := [][]Hash{append(slices.Clone(proof), Hash{})}
	for i := range proof {
		flipped := slices.Clone(proof)
		flipped[i][0] ^= 1
		out = append(out, flipped, slices.Delete(slices.Clone(proof), i, i+1))
	}
	return out
}

func TestInclusion(t *testing.T) {
	tree := grow(40)
	for n := uint64(1); n <= 40; n++ {
		root := tree.Root(n)
		for i := range n {
			proof, leaf := tree.Inclusion(i, n), LeafHash(entry(i))
			if !VerifyInclusion(leaf, i, n, proof, root) {
				t.Fatalf("entry %d of %d: proof refused", i, n)
			}
			if VerifyInclusion(LeafHash([]byte("forged")), i, n, proof, root) ||
				VerifyInclusion(leaf, i^1, n, proof, root) || VerifyInclusion(leaf, n, n, proof, root) {
				t.Fatalf("entry %d of %d: wrong claim accepted", i, n)
			}
			for _, bad := range damaged(proof) {
				if VerifyInclusion(leaf, i, n, bad, root) {
					t.Fatalf("entry %d of %d: damaged proof accepted", i, n)
				}
			}
		}
	}
}

func TestConsistency(t *testing.T) {
	tree := grow(40)
	for n := uint64(0); n <= 40; n++ {
		for m := uint64(0); m <= n; m++ {
			proof := tree.Consistency(m, n)
			if !VerifyConsistency(m, n, proof, tree.Root(m), tree.Root(n)) {
				t.Fatalf("%d to %d: proof refused", m, n)
			}
			for _, bad := range damaged(proof) {
				if VerifyConsistency(m, n, bad, tree.Root(m), tree.Root(n)) {
					t.Fatalf("%d to %d: damaged proof accepted", m, n)
				}
			}
		}
	}
}

// A log that rewrites an old entry cannot link its old root to its new one.
func TestRewrittenHistory(t *testing.T) {
	honest := grow(20)
	for changed := uint64(0); changed < 13; changed++ {
		forked := &Tree{}
		for i := range uint64(20) {
			if i == changed {
				forked.Append([]byte("rewritten"))
			} else {
				forked.Append(entry(i))
			}
		}
		if VerifyConsistency(13, 20, forked.Consistency(13, 20), honest.Root(13), forked.Root(20)) {
			t.Fatalf("rewriting entry %d went unnoticed", changed)
		}
	}
}
