package bls

import "math/big"

// element is a + b*i with i^2 = -1, a number of the field with p^2 elements,
// which there is since p is 3 mod 4.
type element struct{ a, b *big.Int }

func one() element { return element{big.NewInt(1), new(big.Int)} }

func (c *curve) mul(x, y element) element {
	a := new(big.Int).Mul(x.a, y.a)
	a.Sub(a, new(big.Int).Mul(x.b, y.b))
	b := new(big.Int).Mul(x.a, y.b)
	b.Add(b, new(big.Int).Mul(x.b, y.a))
	return element{c.mod(a), c.mod(b)}
}

func (c *curve) power(x element, k *big.Int) element {
	out := one()
	for i := k.BitLen() - 1; i >= 0; i-- {
		out = c.mul(out, out)
		if k.Bit(i) == 1 {
			out = c.mul(out, x)
		}
	}
	return out
}

func (x element) equal(y element) bool { return x.a.Cmp(y.a) == 0 && x.b.Cmp(y.b) == 0 }

// ANCHOR: pairing

// pair is e(P, Q), with e(aP, bQ) = e(P, Q)^(ab).
//
// Miller's algorithm (1986) runs through the doublings and additions that make
// q*P, and multiplies together the values at a second point of the lines they
// draw. That second point is not Q itself but (-x, i*y), a point of the curve
// over the larger field that is independent of P: without it e(P, P) would be 1.
// Vertical lines have values in the smaller field, which the final power sends
// to 1, so they are left out.
func (c *curve) pair(P, Q point) element {
	pairings.Inc()
	f := one()
	if P.zero() || Q.zero() {
		return f
	}
	// The line through a and b, at (-Q.x, i*Q.y).
	line := func(a, b point) {
		s, ok := c.slope(a, b)
		if !ok {
			return
		}
		re := new(big.Int).Add(Q.x, a.x)
		c.mod(re.Mul(re, s).Sub(re, a.y))
		f = c.mul(f, element{re, Q.y})
	}
	t := P
	for i := c.q.BitLen() - 2; i >= 0; i-- {
		f = c.mul(f, f)
		if !t.zero() {
			line(t, t)
			t = c.add(t, t)
		}
		if c.q.Bit(i) == 1 && !t.zero() {
			line(t, P)
			t = c.add(t, P)
		}
	}
	// To the power (p^2-1)/q = (p-1)*h, which puts the result among the q'th
	// roots of 1. The p'th power of a+bi is a-bi.
	conjugate := element{f.a, c.mod(new(big.Int).Neg(f.b))}
	norm := new(big.Int).Mul(f.a, f.a)
	norm.ModInverse(c.mod(norm.Add(norm, new(big.Int).Mul(f.b, f.b))), c.p)
	inverse := element{c.mod(new(big.Int).Mul(conjugate.a, norm)), c.mod(new(big.Int).Mul(conjugate.b, norm))}
	return c.power(c.mul(conjugate, inverse), c.h)
}

// ANCHOR_END: pairing
