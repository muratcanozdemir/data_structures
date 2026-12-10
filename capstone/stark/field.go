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
