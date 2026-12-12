package stark

import (
	"crypto/rand"
	"encoding/binary"
	"math/bits"
)

// ANCHOR: field

// P is 2^64 - 2^32 + 1. Its nonzero elements form a cycle whose length P-1 is
// divisible by 2^32, so there are subgroups of every power-of-two size up to
// that, which the transforms below need.
const P = 0xFFFFFFFF00000001

// generator generates all P-1 nonzero elements.
const generator Elem = 7

// Elem is a number modulo P, always below it.
type Elem uint64

// Add returns a+b.
func (a Elem) Add(b Elem) Elem {
	sum, carry := bits.Add64(uint64(a), uint64(b), 0)
	if carry != 0 || sum >= P {
		sum -= P
	}
	return Elem(sum)
}

// Sub returns a-b.
func (a Elem) Sub(b Elem) Elem {
	difference, borrow := bits.Sub64(uint64(a), uint64(b), 0)
	if borrow != 0 {
		difference += P
	}
	return Elem(difference)
}

// Mul returns a*b.
func (a Elem) Mul(b Elem) Elem {
	high, low := bits.Mul64(uint64(a), uint64(b))
	return Elem(bits.Rem64(high, low, P))
}

// Exp returns a^e.
func (a Elem) Exp(e uint64) Elem {
	result := Elem(1)
	for ; e > 0; e >>= 1 {
		if e&1 == 1 {
			result = result.Mul(a)
		}
		a = a.Mul(a)
	}
	return result
}

// Inv returns 1/a, which is a^(P-2). Zero has no inverse and gives zero.
func (a Elem) Inv() Elem { return a.Exp(P - 2) }

// rootOfUnity generates the subgroup of the given size, a power of two.
func rootOfUnity(size int) Elem { return generator.Exp((P - 1) / uint64(size)) }

// ANCHOR_END: field

// ANCHOR: extension

// Ext is a + b*u, where u^2 = 7: a number in the field of size P^2, about
// 2^128. Seven has no square root modulo P, so these form a field. The trace
// stays in the small field; the verifier's challenges, and everything they are
// multiplied into, are in this one.
type Ext struct {
	A Elem `json:"a"`
	B Elem `json:"b"`
}

// nonSquare is u^2.
const nonSquare Elem = 7

// Add returns x+y.
func (x Ext) Add(y Ext) Ext { return Ext{x.A.Add(y.A), x.B.Add(y.B)} }

// Sub returns x-y.
func (x Ext) Sub(y Ext) Ext { return Ext{x.A.Sub(y.A), x.B.Sub(y.B)} }

// Mul returns x*y.
func (x Ext) Mul(y Ext) Ext {
	return Ext{
		x.A.Mul(y.A).Add(nonSquare.Mul(x.B.Mul(y.B))),
		x.A.Mul(y.B).Add(x.B.Mul(y.A)),
	}
}

// Scale returns x*c, for c in the small field.
func (x Ext) Scale(c Elem) Ext { return Ext{x.A.Mul(c), x.B.Mul(c)} }

// ANCHOR_END: extension

// invertAll inverts every element, none of them zero, with one inversion and
// three multiplications each.
func invertAll(values []Elem) []Elem {
	out := make([]Elem, len(values))
	product := Elem(1)
	for i, v := range values {
		out[i] = product
		product = product.Mul(v)
	}
	inverse := product.Inv()
	for i := len(values) - 1; i >= 0; i-- {
		out[i] = out[i].Mul(inverse)
		inverse = inverse.Mul(values[i])
	}
	return out
}

// randomElems are uniform, and unpredictable.
func randomElems(n int) []Elem {
	out := make([]Elem, 0, n)
	buffer := make([]byte, 8*n)
	for len(out) < n {
		rand.Read(buffer)
		for i := 0; i < len(buffer) && len(out) < n; i += 8 {
			if x := binary.LittleEndian.Uint64(buffer[i:]); x < P {
				out = append(out, Elem(x))
			}
		}
	}
	return out
}

// Inv returns 1/x: the conjugate over the norm, which is in the small field.
// Zero has no inverse and gives zero.
func (x Ext) Inv() Ext {
	norm := x.A.Mul(x.A).Sub(nonSquare.Mul(x.B.Mul(x.B))).Inv()
	return Ext{x.A.Mul(norm), Elem(0).Sub(x.B).Mul(norm)}
}
