package columnar

import (
	"encoding/binary"
	"testing"
)

// Packing a column, as plain values or as runs, keeps every row, and the zone
// map bounds them.
func FuzzEncodeInts(f *testing.F) {
	f.Add([]byte{1, 1, 1, 1, 2, 2, 2, 2, 3, 3, 3, 3})
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, raw []byte) {
		var col []int64
		for len(raw) >= 2 {
			col = append(col, int64(int16(binary.BigEndian.Uint16(raw)))) // short, so that runs are likely
			raw = raw[2:]
		}
		s := encodeInts(col)
		for i, want := range col {
			if got := s.at(i); got != want {
				t.Fatalf("row %d: got %d, want %d", i, got, want)
			}
			if want < s.lo || want > s.hi {
				t.Fatalf("row %d: %d is outside the zone map [%d, %d]", i, want, s.lo, s.hi)
			}
		}
	})
}
