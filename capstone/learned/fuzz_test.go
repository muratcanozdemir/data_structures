package learned

import (
	"encoding/binary"
	"testing"
)

// FuzzSearch reads keys and a query from bytes, for every kind of index.
func FuzzSearch(f *testing.F) {
	f.Add([]byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20, 21, 22, 23, 24}, byte(1))
	f.Add([]byte{255, 255, 255, 255, 255, 255, 255, 255, 0, 0, 0, 0, 0, 0, 0, 1, 0, 0, 0, 0, 0, 0, 1, 0}, byte(3))
	f.Fuzz(func(t *testing.T, b []byte, knob byte) {
		var keys []uint64
		for ; len(b) >= 8; b = b[8:] {
			keys = append(keys, binary.LittleEndian.Uint64(b))
		}
		keys = dedupe(keys)
		p, err := NewPGM(keys, 1+int(knob%16))
		if err != nil {
			t.Fatal(err)
		}
		m, err := NewRMI(keys, 1+int(knob/16))
		if err != nil {
			t.Fatal(err)
		}
		q := []uint64{0, 1, 1 << 63, ^uint64(0)}
		for _, k := range keys {
			q = append(q, k, k-1, k+1)
		}
		agree(t, "pgm", p, keys, q)
		agree(t, "rmi", m, keys, q)
	})
}
