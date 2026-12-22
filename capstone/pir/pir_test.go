package pir

import (
	"bytes"
	"math/bits"
	"math/rand/v2"
	"testing"

	"github.com/muratcanozdemir/data_structures/capstone/bfv"
)

// Small enough to fetch every record many times.
var small = bfv.Params{N: 64, T: 1 << 16, LogQ: 58}

func database(t *testing.T, rng *rand.Rand, n, size int) *Database {
	t.Helper()
	records := make([][]byte, n)
	for i := range records {
		records[i] = make([]byte, size)
		for j := range records[i] {
			records[i][j] = byte(rng.Uint32())
		}
	}
	d, err := NewDatabase(records)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestXOR(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 1))
	for range 100 {
		d := database(t, rng, 1+rng.IntN(70), 1+rng.IntN(40))
		index := rng.IntN(d.Len())
		a, b, err := XORQueries(d.Len(), index)
		if err != nil {
			t.Fatal(err)
		}
		x, err1 := d.XOR(a)
		y, err2 := d.XOR(b)
		got, err3 := XORRecover(x, y)
		if err1 != nil || err2 != nil || err3 != nil || !bytes.Equal(got, d.records[index]) {
			t.Fatalf("record %d of %d: %x, %v %v %v", index, d.Len(), got, err1, err2, err3)
		}
		// The two queries together give the index away: the servers must not
		// share them.
		differ := 0
		for i := range a {
			differ += bits.OnesCount8(a[i] ^ b[i])
		}
		if differ != 1 {
			t.Fatal(differ)
		}
	}
}

// Whichever record is wanted, each server sees each record chosen half the time.
func TestXORQueriesLookAlike(t *testing.T) {
	const n, trials = 24, 4000
	for _, index := range []int{0, 17} {
		var first, second [n]int
		for range trials {
			a, b, _ := XORQueries(n, index)
			for i := range n {
				first[i] += int(a[i/8] >> (i % 8) & 1)
				second[i] += int(b[i/8] >> (i % 8) & 1)
			}
		}
		for i := range n {
			// Six deviations either side.
			for _, count := range []int{first[i], second[i]} {
				if count < trials/2-190 || count > trials/2+190 {
					t.Errorf("wanting %d, record %d chosen %d times of %d", index, i, count, trials)
				}
			}
		}
	}
}

func TestEncrypted(t *testing.T) {
	rng := rand.New(rand.NewPCG(2, 2))
	for _, shape := range [][2]int{{1, 128}, {2, 1}, {7, 33}, {16, 128}, {50, 100}} {
		d := database(t, rng, shape[0], shape[1])
		c, err := NewClient(small, d.Len(), d.Size())
		if err != nil {
			t.Fatal(err)
		}
		for index := range d.Len() {
			q, err := c.Query(index)
			if err != nil {
				t.Fatal(err)
			}
			answer, err := d.Answer(c.Scheme(), q)
			if err != nil {
				t.Fatal(err)
			}
			got, err := c.Recover(answer)
			if err != nil || !bytes.Equal(got, d.records[index]) {
				t.Fatalf("%v, record %d: %x %v, want %x", shape, index, got, err, d.records[index])
			}
		}
	}
}

// The largest database here at the parameters of real size, where the noise is
// greatest: records of all ones, which make the largest digits.
func TestDefaultNoise(t *testing.T) {
	records := make([][]byte, 64)
	for i := range records {
		records[i] = bytes.Repeat([]byte{0xff}, 2*Default.N)
		records[i][0] = byte(i)
	}
	d, err := NewDatabase(records)
	if err != nil {
		t.Fatal(err)
	}
	c, err := NewClient(Default, d.Len(), d.Size())
	if err != nil {
		t.Fatal(err)
	}
	q, _ := c.Query(63)
	answer, err := d.Answer(c.Scheme(), q)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := c.Recover(answer); err != nil || !bytes.Equal(got, records[63]) {
		t.Fatal("wrong record", err)
	}
}

func TestBadUse(t *testing.T) {
	for _, records := range [][][]byte{nil, {{}}, {{1}, {1, 2}}} {
		if _, err := NewDatabase(records); err == nil {
			t.Error(records, "made a database")
		}
	}
	d := database(t, rand.New(rand.NewPCG(3, 3)), 9, 4)
	if _, _, err := XORQueries(9, 9); err == nil {
		t.Error("query past the end")
	}
	if _, err := d.XOR(nil); err == nil {
		t.Error("short query")
	}
	if _, err := XORRecover([]byte{1}, nil); err == nil {
		t.Error("unequal answers")
	}
	for _, p := range []struct {
		params  bfv.Params
		n, size int
	}{{bfv.Params{N: 3}, 1, 1}, {bfv.Params{N: 64, T: 2, LogQ: 58}, 1, 1}, {small, 0, 1}, {small, 1, 129}} {
		if _, err := NewClient(p.params, p.n, p.size); err == nil {
			t.Error(p, "made a client")
		}
	}
	c, err := NewClient(small, 9, 4)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Query(-1); err == nil {
		t.Error("query before the start")
	}
	q, _ := c.Query(0)
	if _, err := d.Answer(c.Scheme(), Query{q.Rows, q.Cols[1:]}); err == nil {
		t.Error("wrong shape answered")
	}
	large := database(t, rand.New(rand.NewPCG(4, 4)), 9, 200)
	if _, err := large.Answer(c.Scheme(), q); err == nil {
		t.Error("records too large for the ring")
	}
	other, _ := bfv.New(bfv.Params{N: 64, T: 12289, LogQ: 58})
	if _, err := d.Answer(other, q); err == nil {
		t.Error("answered with t no power of two")
	}
	if _, err := c.Recover(nil); err == nil {
		t.Error("recovered nothing")
	}
}
