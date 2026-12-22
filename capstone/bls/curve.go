package bls

import (
	"crypto/sha256"
	"math/big"
	"sync"
)

// curve is the parameters. The points of y^2 = x^3 + x modulo a prime p that is
// 3 mod 4 number p+1, so p is chosen to be h*q-1 for the prime q that is to be
// the order of the group.
type curve struct {
	p, q, h *big.Int
	g       point // generates the group of order q
}

// The parameters are found, not copied from anywhere: q is the first prime from
// 2^159, and p the first prime h*q-1 with h a multiple of 4 from 2^352.
var params = sync.OnceValue(func() *curve {
	one, four := big.NewInt(1), big.NewInt(4)
	q := new(big.Int).Lsh(one, 159)
	for !q.ProbablyPrime(32) {
		q.Add(q, one)
	}
	h := new(big.Int).Lsh(one, 352)
	p := new(big.Int)
	for p.Sub(p.Mul(h, q), one); !p.ProbablyPrime(32); p.Sub(p.Mul(h, q), one) {
		h.Add(h, four)
	}
	c := &curve{p: p, q: q, h: h}
	c.g = c.hash("bls generator", nil)
	return c
})

// point is a point of the curve; the zero value is the point at infinity, which
// is the zero of the group.
type point struct{ x, y *big.Int }

func (a point) zero() bool { return a.x == nil }

func (a point) equal(b point) bool {
	if a.zero() || b.zero() {
		return a.zero() == b.zero()
	}
	return a.x.Cmp(b.x) == 0 && a.y.Cmp(b.y) == 0
}

func (c *curve) mod(x *big.Int) *big.Int { return x.Mod(x, c.p) }

func (c *curve) neg(a point) point {
	if a.zero() {
		return a
	}
	return point{a.x, c.mod(new(big.Int).Neg(a.y))}
}

// slope is that of the line through a and b, or of the tangent if they are one
// point. ok is false if the line is vertical.
func (c *curve) slope(a, b point) (s *big.Int, ok bool) {
	top, bottom := new(big.Int), new(big.Int)
	if a.x.Cmp(b.x) == 0 {
		if a.y.Cmp(b.y) != 0 || a.y.Sign() == 0 {
			return nil, false
		}
		// (3x^2 + 1) / 2y
		top.Mul(a.x, a.x).Mul(top, big.NewInt(3)).Add(top, big.NewInt(1))
		bottom.Lsh(a.y, 1)
	} else {
		top.Sub(b.y, a.y)
		bottom.Sub(b.x, a.x)
	}
	bottom.ModInverse(c.mod(bottom), c.p)
	return c.mod(top.Mul(top, bottom)), true
}

// ANCHOR: add

// add is the group's addition: the line through two points meets the curve in a
// third, and the sum is that one reflected.
func (c *curve) add(a, b point) point {
	switch {
	case a.zero():
		return b
	case b.zero():
		return a
	}
	s, ok := c.slope(a, b)
	if !ok {
		return point{}
	}
	x := new(big.Int).Mul(s, s)
	c.mod(x.Sub(x, a.x).Sub(x, b.x))
	y := new(big.Int).Sub(a.x, x)
	c.mod(y.Mul(y, s).Sub(y, a.y))
	return point{x, y}
}

// times is k*a, by doubling and adding.
func (c *curve) times(k *big.Int, a point) point {
	var out point
	for i := k.BitLen() - 1; i >= 0; i-- {
		out = c.add(out, out)
		if k.Bit(i) == 1 {
			out = c.add(out, a)
		}
	}
	return out
}

// ANCHOR_END: add

// valid reports whether a is a point of the group of order q, and not zero.
// What comes from outside must be checked: points of the curve outside the
// group can be made to leak bits of a key.
func (c *curve) valid(a point) bool {
	if a.zero() {
		return false
	}
	left := c.mod(new(big.Int).Mul(a.y, a.y))
	right := new(big.Int).Mul(a.x, a.x)
	c.mod(right.Mul(right, a.x).Add(right, a.x))
	return left.Cmp(right) == 0 && c.times(c.q, a).zero()
}

// ANCHOR: hash

// hash sends a message to a point of the group, so that nobody knows which
// multiple of g it is: try numbers made from the message as x until one has a
// point, then multiply by h to get into the group. domain keeps apart hashes
// that are for different purposes.
func (c *curve) hash(domain string, message []byte) point {
	for try := 0; ; try++ {
		var bytes []byte
		for block := range (c.p.BitLen()+128)/256 + 1 {
			h := sha256.New()
			h.Write([]byte{byte(len(domain))})
			h.Write([]byte(domain))
			h.Write([]byte{byte(try >> 8), byte(try), byte(block)})
			h.Write(message)
			bytes = h.Sum(bytes)
		}
		x := c.mod(new(big.Int).SetBytes(bytes))
		square := new(big.Int).Mul(x, x)
		c.mod(square.Mul(square, x).Add(square, x))
		// As p is 3 mod 4, a square's root is its (p+1)/4'th power.
		y := new(big.Int).Exp(square, new(big.Int).Rsh(new(big.Int).Add(c.p, big.NewInt(1)), 2), c.p)
		if c.mod(new(big.Int).Mul(y, y)).Cmp(square) != 0 {
			continue
		}
		if a := c.times(c.h, point{x, y}); !a.zero() {
			return a
		}
	}
}

// ANCHOR_END: hash
