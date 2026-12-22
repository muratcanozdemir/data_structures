package bfv

import (
	"math/bits"

	"github.com/muratcanozdemir/data_structures/capstone/stark"
)

// Everything lives in the ring of polynomials of degree below n, with x^n = -1.
// Coefficients are kept modulo q = 2^k in the low bits of a uint64.
type poly []uint64

// number is what a transform needs of its coefficients.
type number[T any] interface {
	Add(T) T
	Sub(T) T
	Mul(T) T
}

// ANCHOR: ntt

// transform is the number-theoretic transform: a Fourier transform with a root
// of unity modulo a prime in place of a complex one. roots are the powers of a
// root psi of order 2n, in bit-reversed order, which makes the transform that
// of polynomials modulo x^n+1: multiplying the results element by element
// multiplies the polynomials.
func transform[E number[E]](a, roots []E) {
	n := len(a)
	for m, half := 1, n/2; m < n; m, half = 2*m, half/2 {
		for i := range m {
			w := roots[m+i]
			for j := 2 * i * half; j < 2*i*half+half; j++ {
				u, v := a[j], a[j+half].Mul(w)
				a[j], a[j+half] = u.Add(v), u.Sub(v)
			}
		}
	}
}

// inverse undoes transform. roots are the powers of 1/psi, and scale is 1/n.
func inverse[E number[E]](a, roots []E, scale E) {
	n := len(a)
	for m, half := n/2, 1; m >= 1; m, half = m/2, 2*half {
		for i := range m {
			w := roots[m+i]
			for j := 2 * i * half; j < 2*i*half+half; j++ {
				u, v := a[j], a[j+half]
				a[j], a[j+half] = u.Add(v), u.Sub(v).Mul(w)
			}
		}
	}
	for j := range a {
		a[j] = a[j].Mul(scale)
	}
}

// ANCHOR_END: ntt

// powers is the powers of x in bit-reversed order.
func powers[E number[E]](x, one E, n int) []E {
	out := make([]E, n)
	shift := 64 - bits.Len(uint(n-1))
	p := one
	for i := range n {
		out[bits.Reverse64(uint64(i))>>shift] = p
		p = p.Mul(x)
	}
	return out
}

// wide is a signed 128-bit number.
type wide struct{ hi, lo uint64 }

func (a wide) add(b wide) wide {
	lo, carry := bits.Add64(a.lo, b.lo, 0)
	hi, _ := bits.Add64(a.hi, b.hi, carry)
	return wide{hi, lo}
}

// shifted is v*2^s for a signed v and s below 128.
func shifted(v int64, s int) wide {
	sign := uint64(v >> 63)
	switch {
	case s == 0:
		return wide{sign, uint64(v)}
	case s < 64:
		return wide{uint64(v >> (64 - s)), uint64(v) << s}
	}
	return wide{uint64(v) << (s - 64), 0}
}

// The exact product of two polynomials with coefficients up to 2^57 does not
// fit the prime of the transform, so each is cut into three limbs, small enough
// that the products of limbs do.
const (
	limbs    = 3
	limbBits = 20
	// maxLogQ keeps a sum of two exact products within 127 bits.
	maxLogQ = 58
)

// spread is a polynomial's limbs, transformed.
type spread [limbs][]stark.Elem

type ring struct {
	n, k           int // degree, and log of q
	roots, unroots []stark.Elem
	scale          stark.Elem
}

func newRing(n, k int) *ring {
	// 7 generates the multiplicative group of the field, of order P-1.
	psi := stark.Elem(7).Exp((stark.P - 1) / uint64(2*n))
	return &ring{n: n, k: k, roots: powers(psi, 1, n), unroots: powers(psi.Inv(), 1, n), scale: stark.Elem(n).Inv()}
}

func (r *ring) mask() uint64 { return 1<<r.k - 1 }

// centred is a coefficient as a number from -q/2 to q/2.
func (r *ring) centred(c uint64) int64 { return int64(c<<(64-r.k)) >> (64 - r.k) }

// element is a signed number modulo the prime.
func element(v int64) stark.Elem {
	if v < 0 {
		return stark.Elem(stark.P - uint64(-v))
	}
	return stark.Elem(v)
}

func signed(e stark.Elem) int64 {
	if uint64(e) > stark.P/2 {
		return -int64(stark.P - uint64(e))
	}
	return int64(e)
}

func (r *ring) spread(a poly) spread {
	var s spread
	for l := range limbs {
		s[l] = make([]stark.Elem, r.n)
	}
	for i, c := range a {
		v := r.centred(c)
		for l := range limbs {
			// The top limb keeps the sign; the lower ones are not negative.
			limb := v >> (l * limbBits)
			if l < limbs-1 {
				limb &= 1<<limbBits - 1
			}
			s[l][i] = element(limb)
		}
	}
	for l := range limbs {
		transform(s[l], r.roots)
	}
	return s
}

// ANCHOR: product

// product is the sum of the products of pairs, exactly, as integers.
func (r *ring) product(pairs ...[2]spread) []wide {
	var sums [2*limbs - 1][]stark.Elem
	for d := range sums {
		sums[d] = make([]stark.Elem, r.n)
	}
	for _, p := range pairs {
		for i := range limbs {
			for j := range limbs {
				for x, v := range p[0][i] {
					sums[i+j][x] = sums[i+j][x].Add(v.Mul(p[1][j][x]))
				}
			}
		}
	}
	out := make([]wide, r.n)
	for d, sum := range sums {
		inverse(sum, r.unroots, r.scale)
		for x, v := range sum {
			out[x] = out[x].add(shifted(signed(v), d*limbBits))
		}
	}
	return out
}

// reduce is exact numbers modulo q.
func (r *ring) reduce(a []wide) poly {
	out := make(poly, r.n)
	for i, w := range a {
		out[i] = w.lo & r.mask()
	}
	return out
}

// ANCHOR_END: product

func (r *ring) mul(a, b poly) poly {
	return r.reduce(r.product([2]spread{r.spread(a), r.spread(b)}))
}

func (r *ring) add(a, b poly) poly {
	out := make(poly, r.n)
	for i := range out {
		out[i] = (a[i] + b[i]) & r.mask()
	}
	return out
}

func (r *ring) sub(a, b poly) poly {
	out := make(poly, r.n)
	for i := range out {
		out[i] = (a[i] - b[i]) & r.mask()
	}
	return out
}
