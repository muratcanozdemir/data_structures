package bfv

import (
	crand "crypto/rand"
	"errors"
	"fmt"
	"math/bits"
	"math/rand/v2"
	"sync"
)

// Params choose a scheme.
type Params struct {
	N    int    // coefficients of a polynomial: a power of two
	T    uint64 // plaintexts are numbers modulo this
	LogQ int    // bits of the ciphertext modulus
}

// Default takes one multiplication of any two ciphertexts, with 2048 numbers in
// each.
var Default = Params{N: 2048, T: 65537, LogQ: 58}

// digitBits is the size of the digits in which a polynomial is decomposed for
// relinearization: smaller ones add less noise and take longer.
const digitBits = 10

// Scheme is the public parameters.
type Scheme struct {
	Params
	ring *ring

	slots, unslots []residue // for batching; nil if t does not allow it
	slotScale      residue

	mu     sync.Mutex // guards random
	random *rand.Rand
}

// New makes a scheme.
func New(p Params) (*Scheme, error) {
	if p.N < 4 || p.N > 1<<14 || p.N&(p.N-1) != 0 {
		return nil, fmt.Errorf("bfv: %d coefficients is not a power of two from 4 to 16384", p.N)
	}
	if p.LogQ < 20 || p.LogQ > maxLogQ {
		return nil, fmt.Errorf("bfv: a modulus of %d bits; from 20 to %d", p.LogQ, maxLogQ)
	}
	if p.T < 2 || p.T >= 1<<20 || bits.Len64(p.T) > p.LogQ-12 {
		return nil, fmt.Errorf("bfv: plaintext modulus %d", p.T)
	}
	var seed [32]byte
	crand.Read(seed[:]) // never fails
	s := &Scheme{Params: p, ring: newRing(p.N, p.LogQ), random: rand.New(rand.NewChaCha8(seed))}
	s.batch()
	return s, nil
}

// residue is a number modulo t.
type residue struct{ v, t uint64 }

func (a residue) Add(b residue) residue { return residue{(a.v + b.v) % a.t, a.t} }
func (a residue) Sub(b residue) residue { return residue{(a.v + a.t - b.v) % a.t, a.t} }
func (a residue) Mul(b residue) residue { return residue{a.v * b.v % a.t, a.t} }

func (a residue) exp(e uint64) residue {
	out := residue{1, a.t}
	for ; e > 0; e >>= 1 {
		if e&1 == 1 {
			out = out.Mul(a)
		}
		a = a.Mul(a)
	}
	return out
}

// ANCHOR: batch

// batch prepares to hold n numbers in one polynomial. If t is a prime with 2n
// dividing t-1, then x^n+1 splits modulo t into n factors, and a polynomial is
// as good as its n values at their roots. Adding and multiplying polynomials
// then adds and multiplies those values, each with its own.
func (s *Scheme) batch() {
	t, order := s.T, uint64(2*s.N)
	if (t-1)%order != 0 {
		return
	}
	for d := uint64(2); d*d <= t; d++ {
		if t%d == 0 {
			return
		}
	}
	// A root of order 2n is one whose n'th power is -1.
	for g := uint64(2); g < t; g++ {
		psi := residue{g, t}.exp((t - 1) / order)
		if psi.exp(uint64(s.N)).v == t-1 {
			one := residue{1, t}
			s.slots = powers(psi, one, s.N)
			s.unslots = powers(psi.exp(order-1), one, s.N)
			s.slotScale = residue{uint64(s.N), t}.exp(t - 2)
			return
		}
	}
}

// ANCHOR_END: batch

// Batches reports whether a plaintext holds n separate numbers.
func (s *Scheme) Batches() bool { return s.slots != nil }

// Plaintext is a polynomial modulo t.
type Plaintext []uint64

// Coefficients makes a plaintext with these as its coefficients. Multiplying
// such plaintexts multiplies polynomials.
func (s *Scheme) Coefficients(values []uint64) (Plaintext, error) {
	if len(values) > s.N {
		return nil, fmt.Errorf("bfv: %d values, and there is room for %d", len(values), s.N)
	}
	out := make(Plaintext, s.N)
	for i, v := range values {
		out[i] = v % s.T
	}
	return out, nil
}

// Encode makes a plaintext of up to n numbers that are added and multiplied
// each with its own.
func (s *Scheme) Encode(values []uint64) (Plaintext, error) {
	if !s.Batches() {
		return nil, fmt.Errorf("bfv: %d is not a prime that is 1 modulo %d", s.T, 2*s.N)
	}
	pt, err := s.Coefficients(values)
	if err != nil {
		return nil, err
	}
	s.turn(pt, func(a []residue) { inverse(a, s.unslots, s.slotScale) })
	return pt, nil
}

// Decode gives the numbers back.
func (s *Scheme) Decode(pt Plaintext) ([]uint64, error) {
	if !s.Batches() || len(pt) != s.N {
		return nil, errors.New("bfv: not a batched plaintext")
	}
	out := append(Plaintext{}, pt...)
	s.turn(out, func(a []residue) { transform(a, s.slots) })
	return out, nil
}

func (s *Scheme) turn(a []uint64, f func([]residue)) {
	r := make([]residue, len(a))
	for i, v := range a {
		r[i] = residue{v % s.T, s.T}
	}
	f(r)
	for i, v := range r {
		a[i] = v.v
	}
}

// SecretKey decrypts.
type SecretKey struct{ s poly }

// PublicKey encrypts.
type PublicKey struct{ b, a poly }

// RelinKey lets a product be brought back to two polynomials. It is public.
type RelinKey struct{ b, a []poly }

// Ciphertext is polynomials c with c[0] + c[1]*s + ... = m*q/t + noise.
type Ciphertext struct{ c []poly }

func (s *Scheme) sample(draw func() uint64) poly {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(poly, s.N)
	for i := range out {
		out[i] = draw() & s.ring.mask()
	}
	return out
}

func (s *Scheme) uniform() poly { return s.sample(s.random.Uint64) }

// small is a polynomial of -1, 0 and 1.
func (s *Scheme) small() poly {
	return s.sample(func() uint64 { return uint64(s.random.IntN(3) - 1) })
}

// noise is small errors, spread like a bell of deviation about 3.2.
func (s *Scheme) noise() poly {
	return s.sample(func() uint64 {
		const k = 1<<21 - 1
		v := s.random.Uint64()
		return uint64(bits.OnesCount64(v&k) - bits.OnesCount64(v>>21&k))
	})
}

// ANCHOR: keys

// hide returns (b, a) with b + a*sk = message + noise. To one without sk, b
// looks as random as a: that is the learning-with-errors assumption.
func (s *Scheme) hide(sk SecretKey, message poly) (b, a poly) {
	r := s.ring
	a = s.uniform()
	b = r.sub(r.add(message, s.noise()), r.mul(a, sk.s))
	return b, a
}

// Keys makes a secret key and the public keys that go with it.
func (s *Scheme) Keys() (SecretKey, PublicKey, RelinKey) {
	sk := SecretKey{s.small()}
	var pk PublicKey
	pk.b, pk.a = s.hide(sk, make(poly, s.N))
	// Encryptions of s^2 times each power of the digit base, under s itself.
	var rk RelinKey
	square := s.ring.mul(sk.s, sk.s)
	for shift := 0; shift < s.LogQ; shift += digitBits {
		scaled := make(poly, s.N)
		for i, v := range square {
			scaled[i] = v << shift & s.ring.mask()
		}
		b, a := s.hide(sk, scaled)
		rk.b, rk.a = append(rk.b, b), append(rk.a, a)
	}
	return sk, pk, rk
}

// ANCHOR_END: keys

// lift is m*q/t, rounded: the message placed above the noise. Rounding q/t
// first and then multiplying would be off by up to m, which is noise to no
// purpose.
func (s *Scheme) lift(pt Plaintext) poly {
	out := make(poly, s.N)
	for i, v := range pt {
		m := v % s.T
		lo, carry := bits.Add64(m<<s.LogQ, s.T/2, 0)
		out[i], _ = bits.Div64(m>>(64-s.LogQ)+carry, lo, s.T)
		out[i] &= s.ring.mask()
	}
	return out
}

// ANCHOR: encrypt

// Encrypt encrypts under a public key: the key, an encryption of zero, is
// multiplied by a fresh small polynomial, so that each ciphertext looks new,
// and the message is added.
func (s *Scheme) Encrypt(pk PublicKey, pt Plaintext) Ciphertext {
	operations.Inc("encrypt")
	r := s.ring
	u := s.small()
	return Ciphertext{[]poly{
		r.add(r.add(r.mul(pk.b, u), s.noise()), s.lift(pt)),
		r.add(r.mul(pk.a, u), s.noise()),
	}}
}

// phase is c[0] + c[1]*s + c[2]*s^2 + ...
func (s *Scheme) phase(sk SecretKey, ct Ciphertext) poly {
	r := s.ring
	out, power := ct.c[0], sk.s
	for _, c := range ct.c[1:] {
		out = r.add(out, r.mul(c, power))
		power = r.mul(power, sk.s)
	}
	return out
}

// Decrypt rounds the phase to the nearest multiple of q/t, which removes the
// noise if it is below half of that.
func (s *Scheme) Decrypt(sk SecretKey, ct Ciphertext) Plaintext {
	operations.Inc("decrypt")
	out := make(Plaintext, s.N)
	for i, v := range s.phase(sk, ct) {
		hi, lo := bits.Mul64(v, s.T)
		lo, carry := bits.Add64(lo, 1<<(s.LogQ-1), 0)
		hi += carry
		out[i] = (hi<<(64-s.LogQ) | lo>>s.LogQ) % s.T
	}
	return out
}

// ANCHOR_END: encrypt

// ANCHOR: budget

// Budget is how many bits the noise may still grow before decryption fails. It
// needs the secret key. At zero the answer may already be wrong, and there is
// no telling from the ciphertext.
func (s *Scheme) Budget(sk SecretKey, ct Ciphertext) int {
	var worst int64
	for _, v := range s.phase(sk, ct) {
		// t*phase mod q is what is left when the message is taken away.
		e := s.ring.centred(v * s.T & s.ring.mask())
		worst = max(worst, e, -e)
	}
	return max(0, s.LogQ-1-bits.Len64(uint64(worst)))
}

// ANCHOR_END: budget

// ANCHOR: add

// Add is the encryption of the sum.
func (s *Scheme) Add(x, y Ciphertext) Ciphertext {
	operations.Inc("add")
	if len(x.c) < len(y.c) {
		x, y = y, x
	}
	out := append([]poly{}, x.c...)
	for i, c := range y.c {
		out[i] = s.ring.add(out[i], c)
	}
	return Ciphertext{out}
}

// AddPlain adds a number all know.
func (s *Scheme) AddPlain(x Ciphertext, pt Plaintext) Ciphertext {
	operations.Inc("add_plain")
	out := append([]poly{}, x.c...)
	out[0] = s.ring.add(out[0], s.lift(pt))
	return Ciphertext{out}
}

// MulPlain multiplies by a plaintext all know. The noise grows with the size of
// its coefficients, not of its values.
func (s *Scheme) MulPlain(x Ciphertext, pt Plaintext) Ciphertext {
	operations.Inc("mul_plain")
	// Coefficients above t/2 stand for negative numbers, which are smaller.
	p := make(poly, s.N)
	for i, v := range pt {
		if v > s.T/2 {
			v -= s.T
		}
		p[i] = v & s.ring.mask()
	}
	out := make([]poly, len(x.c))
	for i, c := range x.c {
		out[i] = s.ring.mul(c, p)
	}
	return Ciphertext{out}
}

// ANCHOR_END: add

// ANCHOR: multiply

// scale is exact numbers times t/q, rounded, modulo q.
func (s *Scheme) scale(a []wide) poly {
	out := make(poly, s.N)
	k := s.LogQ
	for i, w := range a {
		// w = high*q + low, so t*w/q = t*high + t*low/q.
		high := w.hi<<(64-k) | w.lo>>k
		hi, lo := bits.Mul64(w.lo&s.ring.mask(), s.T)
		lo, carry := bits.Add64(lo, 1<<(k-1), 0)
		out[i] = (high*s.T + ((hi+carry)<<(64-k) | lo>>k)) & s.ring.mask()
	}
	return out
}

// Mul is the encryption of the product. Read as polynomials in s, two
// ciphertexts multiply to one with three terms, whose phase is the product of
// theirs: (m*q/t)(m'*q/t). Scaling by t/q leaves m*m'*q/t. The scaling must be
// of the exact integers, before anything is reduced modulo q.
func (s *Scheme) Mul(x, y Ciphertext, rk RelinKey) (Ciphertext, error) {
	if len(x.c) != 2 || len(y.c) != 2 {
		return Ciphertext{}, errors.New("bfv: factors must have two parts")
	}
	operations.Inc("mul")
	r := s.ring
	a0, a1 := r.spread(x.c[0]), r.spread(x.c[1])
	b0, b1 := r.spread(y.c[0]), r.spread(y.c[1])
	c0 := s.scale(r.product([2]spread{a0, b0}))
	c1 := s.scale(r.product([2]spread{a0, b1}, [2]spread{a1, b0}))
	c2 := s.scale(r.product([2]spread{a1, b1}))
	return s.relinearize(Ciphertext{[]poly{c0, c1, c2}}, rk), nil
}

// ANCHOR_END: multiply

// ANCHOR: relinearize

// relinearize trades the s^2 term for terms in 1 and s, using the encryptions
// of s^2. Multiplying them by c[2] itself would multiply their noise by
// numbers as large as q, so c[2] is taken apart into small digits.
func (s *Scheme) relinearize(ct Ciphertext, rk RelinKey) Ciphertext {
	r := s.ring
	c0, c1 := ct.c[0], ct.c[1]
	for d := range rk.b {
		digit := make(poly, s.N)
		for i, v := range ct.c[2] {
			digit[i] = v >> (d * digitBits) & (1<<digitBits - 1)
		}
		c0 = r.add(c0, r.mul(digit, rk.b[d]))
		c1 = r.add(c1, r.mul(digit, rk.a[d]))
	}
	return Ciphertext{[]poly{c0, c1}}
}

// ANCHOR_END: relinearize
