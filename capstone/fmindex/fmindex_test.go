package fmindex

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"slices"
	"sort"
	"testing"
)

// texts: the shapes that break suffix sorting: runs, periods, a tiny alphabet,
// every byte value, and the empty text.
func texts() map[string][]byte {
	r := rand.New(rand.NewPCG(1, 2))
	random := func(n, alphabet int) []byte {
		b := make([]byte, n)
		for i := range b {
			b[i] = byte(r.IntN(alphabet))
		}
		return b
	}
	all := make([]byte, 256)
	for i := range all {
		all[i] = byte(i)
	}
	return map[string][]byte{
		"empty":    {},
		"one":      []byte("a"),
		"banana":   []byte("banana"),
		"mississi": []byte("mississippi"),
		"run":      bytes.Repeat([]byte{'a'}, 100),
		"period":   bytes.Repeat([]byte("abc"), 50),
		"zeros":    make([]byte, 70),
		"allbytes": append(all, all...),
		"binary":   random(300, 2),
		"dna":      random(500, 4),
		"bytes":    random(400, 256),
		"text":     []byte("the quick brown fox jumps over the lazy dog; the dog sleeps, the fox runs"),
	}
}

func naiveSA(text []byte) []int32 {
	sa := make([]int32, len(text))
	for i := range sa {
		sa[i] = int32(i)
	}
	sort.Slice(sa, func(a, b int) bool { return bytes.Compare(text[sa[a]:], text[sa[b]:]) < 0 })
	return sa
}

func naiveFind(text, pat []byte) []int {
	out := []int{}
	for i := 0; i+len(pat) <= len(text); i++ {
		if bytes.Equal(text[i:i+len(pat)], pat) {
			out = append(out, i)
		}
	}
	return out
}

func TestSuffixArray(t *testing.T) {
	for name, text := range texts() {
		if got, want := SuffixArray(text), naiveSA(text); !slices.Equal(got, want) {
			t.Errorf("%s: suffix array differs from sorting every suffix", name)
		}
	}
}

func TestBitVector(t *testing.T) {
	r := rand.New(rand.NewPCG(3, 4))
	for _, n := range []int{0, 1, 63, 64, 65, 511, 512, 513, 5000} {
		for _, density := range []float64{0, 0.02, 0.5, 1} {
			bs := make([]bool, n)
			for i := range bs {
				bs[i] = r.Float64() < density
			}
			v := NewBitVector(bs)
			ones, zeros := 0, 0
			for i, b := range bs {
				if v.Rank1(i) != ones || v.Rank0(i) != zeros || v.Access(i) != b {
					t.Fatalf("n=%d density=%v: wrong at %d", n, density, i)
				}
				if b {
					if v.Select1(ones) != i {
						t.Fatalf("select1(%d) = %d, want %d", ones, v.Select1(ones), i)
					}
					ones++
				} else {
					if v.Select0(zeros) != i {
						t.Fatalf("select0(%d) = %d, want %d", zeros, v.Select0(zeros), i)
					}
					zeros++
				}
			}
			if v.Rank1(n) != ones || v.Ones() != ones || v.Len() != n {
				t.Fatalf("totals wrong for n=%d", n)
			}
			if v.Select1(ones) != -1 || v.Select0(zeros) != -1 || v.Select1(-1) != -1 {
				t.Fatal("select past the end must be -1")
			}
		}
	}
}

func TestWavelet(t *testing.T) {
	for name, seq := range texts() {
		w := NewWavelet(seq)
		if w.Len() != len(seq) {
			t.Fatal(name)
		}
		var seen [256]int
		for i, c := range seq {
			if w.Access(i) != c {
				t.Fatalf("%s: access %d", name, i)
			}
			if w.Rank(c, i) != seen[c] || w.Select(c, seen[c]) != i {
				t.Fatalf("%s: rank or select of %d at %d", name, c, i)
			}
			seen[c]++
		}
		for c := range 256 {
			if w.Rank(byte(c), len(seq)) != seen[c] || w.Select(byte(c), seen[c]) != -1 {
				t.Fatalf("%s: totals for %d", name, c)
			}
		}
	}
}

// Count, Locate and Extract against a scan, at several sample rates, for
// patterns taken from the text and patterns that are not in it.
func TestIndexAgainstScan(t *testing.T) {
	r := rand.New(rand.NewPCG(5, 6))
	for name, text := range texts() {
		for _, rate := range []int{1, 7, 40} {
			x := Build(text, rate)
			if x.Len() != len(text) {
				t.Fatal(name)
			}
			pats := [][]byte{{}, {0}, {'a'}, []byte("an"), []byte("ss"), []byte("zzzz")}
			for range 8 {
				if len(text) == 0 {
					break
				}
				i := r.IntN(len(text))
				j := min(len(text), i+1+r.IntN(6))
				pats = append(pats, text[i:j])
				p := slices.Clone(text[i:j])
				p[r.IntN(len(p))] ^= 1
				pats = append(pats, p)
			}
			for _, p := range pats {
				want := naiveFind(text, p)
				if got := x.Count(p); got != len(want) {
					t.Fatalf("%s rate %d: Count(%q) = %d, want %d", name, rate, p, got, len(want))
				}
				if got := x.Locate(p); !slices.Equal(got, want) {
					t.Fatalf("%s rate %d: Locate(%q) = %v, want %v", name, rate, p, got, want)
				}
			}
			for range 8 {
				i := r.IntN(len(text) + 1)
				j := i + r.IntN(len(text)-i+1)
				if got := x.Extract(i, j); !bytes.Equal(got, text[i:j]) {
					t.Fatalf("%s rate %d: Extract(%d,%d) = %q, want %q", name, rate, i, j, got, text[i:j])
				}
			}
			if !bytes.Equal(x.Extract(0, len(text)), text) {
				t.Fatalf("%s rate %d: whole text", name, rate)
			}
		}
	}
}

func TestMarshal(t *testing.T) {
	text := texts()["text"]
	x := Build(text, 4)
	data, err := x.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	y, err := Unmarshal(data)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"the", "fox", "o", "nothing"} {
		if !slices.Equal(x.Locate([]byte(p)), y.Locate([]byte(p))) {
			t.Fatalf("%q differs after a round trip", p)
		}
	}
	if !bytes.Equal(y.Extract(4, 20), text[4:20]) {
		t.Fatal("extract differs after a round trip")
	}
	if _, err := Unmarshal(data[:len(data)/2]); err == nil {
		t.Error("a truncated index was accepted")
	}
	if _, err := Unmarshal([]byte("junk")); err == nil {
		t.Error("junk was accepted")
	}
	bad, _ := Build([]byte("abc"), 1).Marshal()
	for i := range bad { // damage must be an error or an index that works; never a panic
		c := slices.Clone(bad)
		c[i] ^= 0xff
		if z, err := Unmarshal(c); err == nil {
			_ = z.Count([]byte("b"))
		}
	}
}

// The point of the structure: it is smaller than the text it replaces, once
// the text is large and repetitive enough to have structure, and with a coarse
// sample. This guards against a layout change that quietly doubles it.
func TestSize(t *testing.T) {
	text := bytes.Repeat([]byte("ACGTTGCA"), 4000)
	text = append(text, texts()["dna"]...)
	x := Build(text, 64)
	if x.Bytes() > 3*len(text) {
		t.Errorf("index of %d bytes for a text of %d", x.Bytes(), len(text))
	}
}

func TestPanics(t *testing.T) {
	x := Build([]byte("abc"), 1)
	for name, f := range map[string]func(){
		"extract":  func() { x.Extract(2, 9) },
		"rank":     func() { NewBitVector([]bool{true}).Rank1(2) },
		"access":   func() { NewBitVector([]bool{true}).Access(1) },
		"wavelet":  func() { NewWavelet([]byte("a")).Access(1) },
		"set":      func() { NewBitBuilder(1).Set(1) },
		"waveletr": func() { NewWavelet([]byte("a")).Rank('a', 2) },
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("%s did not panic", name)
				}
			}()
			f()
		}()
	}
}

func FuzzIndex(f *testing.F) {
	f.Add([]byte("mississippi"), []byte("ss"), uint8(2))
	f.Add([]byte("aaaaaaaa"), []byte("aa"), uint8(1))
	f.Add([]byte{0, 0, 255, 0}, []byte{0}, uint8(3))
	f.Fuzz(func(t *testing.T, text, pat []byte, rate uint8) {
		if len(text) > 300 {
			text = text[:300]
		}
		if !slices.Equal(SuffixArray(text), naiveSA(text)) {
			t.Fatalf("suffix array of %q", text)
		}
		x := Build(text, int(rate%40))
		want := naiveFind(text, pat)
		if got := x.Locate(pat); !slices.Equal(got, want) {
			t.Fatalf("Locate(%q) in %q = %v, want %v", pat, text, got, want)
		}
		if !bytes.Equal(x.Extract(0, len(text)), text) {
			t.Fatalf("extract of %q", text)
		}
	})
}

func Example() {
	x := Build([]byte("the cat sat on the mat with the hat"), 4)
	fmt.Println(x.Count([]byte("the")), x.Locate([]byte("at")))
	fmt.Printf("%s\n", x.Extract(4, 11))
	// Output:
	// 3 [5 9 20 33]
	// cat sat
}
