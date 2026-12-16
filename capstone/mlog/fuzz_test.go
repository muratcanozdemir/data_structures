package mlog

import (
	"bytes"
	"testing"
)

// Whatever a prover sends, the verifiers answer without a panic, and accept
// only the proof the tree itself would give.
func FuzzVerify(f *testing.F) {
	f.Add(uint8(7), uint8(3), uint8(5), []byte{})
	f.Add(uint8(1), uint8(0), uint8(0), bytes.Repeat([]byte{1}, 32))
	f.Add(uint8(0), uint8(9), uint8(9), bytes.Repeat([]byte{2}, 96))
	f.Fuzz(func(t *testing.T, size, index, old uint8, junk []byte) {
		var tree Tree
		for i := range size {
			tree.Append([]byte{i})
		}
		n := uint64(size)
		var proof []Hash
		for len(junk) >= len(Hash{}) && len(proof) < 64 {
			var h Hash
			copy(h[:], junk)
			proof, junk = append(proof, h), junk[len(h):]
		}
		leaf := LeafHash([]byte{index})
		ok := VerifyInclusion(leaf, uint64(index), n, proof, tree.Root(n))
		if ok && uint64(index) >= n {
			t.Fatal("proved a leaf that is not in the tree")
		}
		if ok && !sameHashes(proof, tree.Inclusion(uint64(index), n)) {
			t.Fatal("accepted a proof the tree would not give")
		}
		m := uint64(old)
		if VerifyConsistency(m, n, proof, tree.Root(min(m, n)), tree.Root(n)) && m <= n && m > 0 && n > m &&
			!sameHashes(proof, tree.Consistency(m, n)) {
			t.Fatal("accepted a consistency proof the tree would not give")
		}
	})
}

func sameHashes(a, b []Hash) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func FuzzHashText(f *testing.F) {
	f.Add([]byte("00"))
	f.Add(bytes.Repeat([]byte("ab"), 32))
	f.Fuzz(func(t *testing.T, text []byte) {
		var h Hash
		if h.UnmarshalText(text) != nil {
			return
		}
		again, _ := h.MarshalText()
		if !bytes.EqualFold(again, text) {
			t.Fatalf("%q came back as %q", text, again)
		}
	})
}
