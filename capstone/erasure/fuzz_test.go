package erasure

import (
	"bytes"
	"testing"
)

// Any k of the k+m shards are enough to get the data back.
func FuzzReconstruct(f *testing.F) {
	f.Add([]byte("hello, erasure"), uint8(4), uint8(2), uint16(0b101))
	f.Add([]byte{}, uint8(1), uint8(1), uint16(1))
	f.Fuzz(func(t *testing.T, data []byte, k, m uint8, lost uint16) {
		k, m = k%8+1, m%5
		code, err := New(int(k), int(m))
		if err != nil {
			t.Fatal(err)
		}
		shards := code.Encode(data)
		dropped := 0
		for i := range shards {
			if lost>>(i%16)&1 == 1 && dropped < int(m) {
				shards[i], dropped = nil, dropped+1
			}
		}
		if err := code.Reconstruct(shards); err != nil {
			t.Fatalf("%d+%d with %d lost: %v", k, m, dropped, err)
		}
		if got := code.Join(shards, len(data)); !bytes.Equal(got, data) {
			t.Fatalf("got %q, want %q", got, data)
		}
	})
}
