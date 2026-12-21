package oblivious

import (
	"slices"
	"testing"
)

func matrix(rows, cols int) []uint64 {
	a := make([]uint64, rows*cols)
	for i := range a {
		a[i] = uint64(i) * 7919
	}
	return a
}

func TestTransposeIsRight(t *testing.T) {
	for _, d := range [][2]int{{1, 1}, {1, 7}, {7, 1}, {5, 3}, {16, 16}, {37, 64}, {100, 9}} {
		rows, cols := d[0], d[1]
		a := matrix(rows, cols)
		want := make([]uint64, len(a))
		for i := 0; i < rows; i++ {
			for j := 0; j < cols; j++ {
				want[j*rows+i] = a[i*cols+j]
			}
		}
		for name, f := range map[string]func(a, b []uint64, rows, cols int, c *Cache){"naive": TransposeNaive, "recursive": Transpose} {
			b := make([]uint64, len(a))
			f(a, b, rows, cols, nil)
			if !slices.Equal(b, want) {
				t.Fatalf("%s, %d by %d", name, rows, cols)
			}
		}
	}
}

func transposeMisses(f func(a, b []uint64, rows, cols int, c *Cache), n, block, words int) int {
	a, b := matrix(n, n), make([]uint64, n*n)
	c := NewCache(block, words)
	f(a, b, n, n, c)
	return c.Misses()
}

func TestRecursiveTransposeReadsEachBlockOnce(t *testing.T) {
	const n, words = 256, 4096 // a column of the matrix has more blocks than the cache holds, for 32 and up; and the cache is tall: words >= B*B
	for _, block := range []int{8, 32, 64} {
		naive := transposeMisses(TransposeNaive, n, block, words)
		rec := transposeMisses(Transpose, n, block, words)
		floor := 2 * n * n / block // each block of a and of b, once
		t.Logf("B=%2d naive %6d recursive %6d floor %6d", block, naive, rec, floor)
		if rec > 2*floor {
			t.Errorf("B=%d: recursive took %d, more than twice the floor of %d", block, rec, floor)
		}
		if block >= 32 && naive < 4*rec {
			t.Errorf("B=%d: naive took %d, not much above recursive %d", block, naive, rec)
		}
	}
}
