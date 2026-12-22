package bfv

import (
	"math/big"
	"math/rand/v2"
	"slices"
	"testing"
)

func scheme(t testing.TB, p Params) *Scheme {
	t.Helper()
	s, err := New(p)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// Small enough to run many times; 12289 is a prime that is 1 modulo 2048, and
// batches.
var small = Params{N: 64, T: 12289, LogQ: 58}

// The exact product against math/big and the definition.
func TestProduct(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 1))
	for _, k := range []int{20, 41, 58} {
		r := newRing(32, k)
		for trial := range 20 {
			a, b, c, d := make(poly, 32), make(poly, 32), make(poly, 32), make(poly, 32)
			for _, p := range []poly{a, b, c, d} {
				for i := range p {
					p[i] = rng.Uint64() & r.mask()
					if trial == 0 {
						p[i] = 1 << (k - 1) // the largest there is
					}
				}
			}
			got := r.product([2]spread{r.spread(a), r.spread(b)}, [2]spread{r.spread(c), r.spread(d)})
			want := make([]*big.Int, 32)
			for i := range want {
				want[i] = new(big.Int)
			}
			for _, pair := range [][2]poly{{a, b}, {c, d}} {
				for i := range 32 {
					for j := range 32 {
						v := new(big.Int).Mul(big.NewInt(r.centred(pair[0][i])), big.NewInt(r.centred(pair[1][j])))
						if i+j >= 32 {
							v.Neg(v)
						}
						want[(i+j)%32].Add(want[(i+j)%32], v)
					}
				}
			}
			for i, w := range got {
				g := new(big.Int).Lsh(big.NewInt(int64(w.hi)), 64)
				g.Add(g, new(big.Int).SetUint64(w.lo))
				if g.Cmp(want[i]) != 0 {
					t.Fatalf("k %d trial %d coefficient %d: %v, want %v", k, trial, i, g, want[i])
				}
			}
		}
	}
}

func values(rng *rand.Rand, s *Scheme) []uint64 {
	out := make([]uint64, s.N)
	for i := range out {
		out[i] = rng.Uint64N(s.T)
	}
	return out
}

func encode(t testing.TB, s *Scheme, v []uint64) Plaintext {
	t.Helper()
	pt, err := s.Encode(v)
	if err != nil {
		t.Fatal(err)
	}
	return pt
}

// Every operation on ciphertexts does to the hidden numbers what it says.
func TestOperations(t *testing.T) {
	s := scheme(t, small)
	sk, pk, rk := s.Keys()
	rng := rand.New(rand.NewPCG(2, 2))
	check := func(what string, ct Ciphertext, want []uint64) {
		t.Helper()
		got, err := s.Decode(s.Decrypt(sk, ct))
		if err != nil || !slices.Equal(got, want) || s.Budget(sk, ct) == 0 {
			t.Fatalf("%s: budget %d, %v\ngot  %v\nwant %v", what, s.Budget(sk, ct), err, got, want)
		}
	}
	each := func(x, y []uint64, f func(a, b uint64) uint64) []uint64 {
		out := make([]uint64, len(x))
		for i := range out {
			out[i] = f(x[i], y[i]) % s.T
		}
		return out
	}
	sum := func(a, b uint64) uint64 { return a + b }
	product := func(a, b uint64) uint64 { return a * b }
	for range 30 {
		x, y, z := values(rng, s), values(rng, s), values(rng, s)
		cx, cy := s.Encrypt(pk, encode(t, s, x)), s.Encrypt(pk, encode(t, s, y))
		check("encrypt", cx, x)
		check("add", s.Add(cx, cy), each(x, y, sum))
		check("add plain", s.AddPlain(cx, encode(t, s, z)), each(x, z, sum))
		check("mul plain", s.MulPlain(cx, encode(t, s, z)), each(x, z, product))
		xy, err := s.Mul(cx, cy, rk)
		if err != nil {
			t.Fatal(err)
		}
		check("mul", xy, each(x, y, product))
		check("mul then add", s.Add(xy, cx), each(each(x, y, product), x, sum))
		if s.Budget(sk, xy) >= s.Budget(sk, cx) {
			t.Fatalf("a product left budget %d of %d", s.Budget(sk, xy), s.Budget(sk, cx))
		}
	}
}

// With t = 2 the noise grows slowly enough for several multiplications, and at
// last too much.
func TestDepth(t *testing.T) {
	s := scheme(t, Params{N: 64, T: 2, LogQ: 58})
	sk, pk, rk := s.Keys()
	if s.Batches() {
		t.Fatal("2 cannot batch")
	}
	one, _ := s.Coefficients([]uint64{1})
	ct := s.Encrypt(pk, one)
	depth, budget := 0, s.Budget(sk, ct)
	for {
		next, err := s.Mul(ct, ct, rk)
		if err != nil {
			t.Fatal(err)
		}
		ct = next
		left := s.Budget(sk, ct)
		if left == 0 {
			break
		}
		if left >= budget || !slices.Equal(s.Decrypt(sk, ct), one) {
			t.Fatalf("depth %d: budget %d after %d", depth+1, left, budget)
		}
		depth, budget = depth+1, left
	}
	if depth < 2 {
		t.Errorf("only %d multiplications", depth)
	}
}

// A ciphertext says nothing without the key: the same number encrypts
// differently, and another key reads nonsense.
func TestHiding(t *testing.T) {
	s := scheme(t, small)
	_, pk, _ := s.Keys()
	other, _, _ := s.Keys()
	pt := encode(t, s, []uint64{7, 7, 7})
	a, b := s.Encrypt(pk, pt), s.Encrypt(pk, pt)
	if slices.Equal(a.c[0], b.c[0]) || slices.Equal(a.c[1], b.c[1]) {
		t.Error("two encryptions are alike")
	}
	if slices.Equal(s.Decrypt(other, a), pt) || s.Budget(other, a) > 2 {
		t.Error("the wrong key worked")
	}
}

func TestDefault(t *testing.T) {
	s := scheme(t, Default)
	sk, pk, rk := s.Keys()
	x := encode(t, s, []uint64{3, 1000, 65536})
	cx := s.Encrypt(pk, x)
	xx, err := s.Mul(cx, cx, rk)
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.Decode(s.Decrypt(sk, xx))
	if err != nil || !slices.Equal(got[:4], []uint64{9, 1000 * 1000 % 65537, 1, 0}) || s.Budget(sk, xx) < 5 {
		t.Fatal(got[:4], s.Budget(sk, xx), err)
	}
}

func TestBadUse(t *testing.T) {
	for _, p := range []Params{{N: 3, T: 2, LogQ: 40}, {N: 64, T: 2, LogQ: 59}, {N: 64, T: 1, LogQ: 40}, {N: 64, T: 1 << 19, LogQ: 24}} {
		if _, err := New(p); err == nil {
			t.Error(p)
		}
	}
	// 1025 is 1 modulo 128 and not prime.
	for _, p := range []Params{{N: 64, T: 1025, LogQ: 58}, {N: 64, T: 11, LogQ: 58}} {
		s := scheme(t, p)
		if _, err := s.Encode(nil); err == nil || s.Batches() {
			t.Error(p, "batches")
		}
		if _, err := s.Decode(make(Plaintext, 64)); err == nil {
			t.Error(p, "decodes")
		}
	}
	s := scheme(t, small)
	if _, err := s.Encode(make([]uint64, 65)); err == nil {
		t.Error("too many values")
	}
	if _, err := s.Coefficients(make([]uint64, 65)); err == nil {
		t.Error("too many coefficients")
	}
	_, pk, rk := s.Keys()
	ct := s.Encrypt(pk, nil)
	three := Ciphertext{append(slices.Clone(ct.c), ct.c[0])}
	if _, err := s.Mul(three, ct, rk); err == nil {
		t.Error("three parts multiplied")
	}
	if got := s.Add(ct, three); len(got.c) != 3 {
		t.Error("add lost a part")
	}
}

func BenchmarkMul(b *testing.B) {
	s := scheme(b, Default)
	_, pk, rk := s.Keys()
	ct := s.Encrypt(pk, nil)
	for b.Loop() {
		s.Mul(ct, ct, rk)
	}
}
