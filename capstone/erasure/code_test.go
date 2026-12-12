package erasure

import (
	"bytes"
	"errors"
	"math/bits"
	"math/rand/v2"
	"testing"
)

// slowMul multiplies bit by bit, to check the tables.
func slowMul(a, b byte) (out byte) {
	x := int(a)
	for i := range 8 {
		if b>>i&1 == 1 {
			out ^= byte(x)
		}
		if x <<= 1; x >= 256 {
			x ^= 0x11d
		}
	}
	return out
}

func TestField(t *testing.T) {
	for a := range 256 {
		for b := range 256 {
			if got, want := mul(byte(a), byte(b)), slowMul(byte(a), byte(b)); got != want {
				t.Fatalf("%d*%d = %d, not %d", a, b, got, want)
			}
		}
		if a != 0 && mul(byte(a), inverse(byte(a))) != 1 {
			t.Fatalf("inverse of %d", a)
		}
	}
}

// Every way of losing up to m shards is survived, and any more is not.
func TestEveryLoss(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	for _, shape := range [][2]int{{1, 1}, {2, 1}, {4, 2}, {6, 3}, {3, 0}} {
		k, m := shape[0], shape[1]
		c, err := New(k, m)
		if err != nil {
			t.Fatal(err)
		}
		for _, length := range []int{0, 1, k, 97, 1000} {
			data := make([]byte, length)
			for i := range data {
				data[i] = byte(rng.IntN(256))
			}
			whole := c.Encode(data)
			for lost := range 1 << (k + m) {
				shards := c.Encode(data)
				for i := range shards {
					if lost>>i&1 == 1 {
						shards[i] = nil
					}
				}
				err := c.Reconstruct(shards)
				if bits.OnesCount(uint(lost)) > m {
					if !errors.Is(err, ErrTooFew) {
						t.Fatalf("%d+%d lost %b: %v", k, m, lost, err)
					}
					continue
				}
				if err != nil {
					t.Fatalf("%d+%d lost %b: %v", k, m, lost, err)
				}
				for i := range shards {
					if !bytes.Equal(shards[i], whole[i]) {
						t.Fatalf("%d+%d lost %b: shard %d is wrong", k, m, lost, i)
					}
				}
				if !bytes.Equal(c.Join(shards, length), data) {
					t.Fatalf("%d+%d: the data changed", k, m)
				}
			}
		}
	}
}

func TestBadShapes(t *testing.T) {
	for _, shape := range [][2]int{{0, 1}, {1, -1}, {200, 57}} {
		if _, err := New(shape[0], shape[1]); err == nil {
			t.Errorf("%v was accepted", shape)
		}
	}
}

func BenchmarkEncode(b *testing.B) {
	c, _ := New(4, 2)
	data := make([]byte, 1<<20)
	b.SetBytes(1 << 20)
	for b.Loop() {
		c.Encode(data)
	}
}
