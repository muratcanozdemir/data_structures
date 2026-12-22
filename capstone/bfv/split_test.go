package bfv

import (
	"slices"
	"testing"
)

func TestSplit(t *testing.T) {
	s := scheme(t, Params{N: 64, T: 1 << 16, LogQ: 58})
	sk, pk, _ := s.Keys()
	pt, _ := s.Coefficients([]uint64{1, 2, 65535})
	ct := s.Encrypt(pk, pt)
	parts, err := s.Split(ct)
	if err != nil || len(parts) != 8 || s.Size(ct) != 2*64*58/8 {
		t.Fatal(len(parts), s.Size(ct), err)
	}
	back, err := s.Join(parts)
	if err != nil || !slices.Equal(back.c[0], ct.c[0]) || !slices.Equal(back.c[1], ct.c[1]) || !slices.Equal(s.Decrypt(sk, back), pt) {
		t.Fatal("not the ciphertext that was split", err)
	}
	for _, bad := range [][]Plaintext{nil, parts[:3], {nil, nil, nil, nil}} {
		if _, err := s.Join(bad); err == nil {
			t.Error(len(bad), "digits joined")
		}
	}
	odd := scheme(t, small)
	if _, err := odd.Split(ct); err == nil {
		t.Error("split with t no power of two")
	}
	if _, err := odd.Join(parts); err == nil {
		t.Error("joined with t no power of two")
	}
}
