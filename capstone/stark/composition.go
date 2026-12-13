package stark

import (
	"slices"

	"github.com/muratcanozdemir/data_structures/capstone/transcript"
)

// ANCHOR: composition

// composition combines every claim into one polynomial, which has a low degree
// exactly when all of them hold (except with negligible probability, over the
// random weights):
//
//   - the next row's values are the same column one step on, t(g*x);
//   - each column t has a degree below the trace bound, so t and
//     x^(composition-trace) * t are both below the composition bound;
//   - each transition constraint is zero on all rows but the last, so it is
//     divisible by (x^length - 1) / (x - last);
//   - each boundary value is right, so t(x) - value is divisible by x - row.
type composition struct {
	air     AIR
	random  []Ext // the challenges of the second round
	sizes   sizes
	weights []Ext
	rows    []Elem   // the point of each boundary's row
	last    Elem     // the point of the last row
	public  [][]Elem // the public columns, as coefficients
}

func newComposition(t *transcript.Transcript, air AIR, s sizes, random []Ext) *composition {
	c := &composition{air: air, random: random, sizes: s}
	zeros, public := make([]Elem, air.Width), make([]Elem, len(air.Public))
	claims := 3*air.columns() + len(air.Transition(zeros, zeros, public)) + len(air.Boundary)
	if x := air.Extra; x != nil {
		more := make([]Elem, x.Width)
		claims += len(x.Transition(zeros, zeros, more, more, public, random))
	}
	for range claims {
		c.weights = append(c.weights, challengeExt(t))
	}
	for _, column := range air.Public {
		c.public = append(c.public, interpolate(column))
	}
	w := rootOfUnity(s.length)
	c.last = w.Exp(uint64(s.length - 1))
	for _, b := range air.Boundary {
		c.rows = append(c.rows, w.Exp(uint64(b.Row)))
	}
	return c
}

// point is what the formula needs to know about x, apart from the trace. The
// inverses are given, so that the prover can compute many at once.
type point struct {
	shift    Elem   // x^(composition-trace)
	zeros    Elem   // (x - last) / (x^length - 1)
	boundary []Elem // 1 / (x - row), for each boundary
	public   []Elem // the public columns at x
}

// at is the value at x of the polynomial with these coefficients.
func at(coefficients []Elem, x Elem) Elem {
	sum := Elem(0)
	for _, coefficient := range slices.Backward(coefficients) {
		sum = sum.Mul(x).Add(coefficient)
	}
	return sum
}

// at evaluates the composition at one point, from the trace's row there and the
// row one step further on. mask is the value of a random polynomial, committed
// with the trace, that keeps the result from showing anything about it.
func (c *composition) at(p point, row, next []Elem, mask Ext) Ext {
	sum, i := mask, 0
	add := func(term Elem) {
		sum = sum.Add(c.weights[i].Scale(term))
		i++
	}
	for j, value := range row {
		add(value)
		add(value.Mul(p.shift))
		add(next[j])
	}
	// row and next are of both tables, the extra one last.
	w := c.air.Width
	for _, constraint := range c.air.Transition(row[:w], next[:w], p.public) {
		add(constraint.Mul(p.zeros))
	}
	if x := c.air.Extra; x != nil {
		for _, constraint := range x.Transition(row[:w], next[:w], row[w:], next[w:], p.public, c.random) {
			sum = sum.Add(c.weights[i].Mul(constraint.Scale(p.zeros)))
			i++
		}
	}
	for j, b := range c.air.Boundary {
		add(row[b.Column].Sub(b.Value).Mul(p.boundary[j]))
	}
	return sum
}

// pointAt works out a single point, for the verifier.
func (c *composition) pointAt(x Elem) point {
	p := point{
		shift: x.Exp(uint64(c.sizes.composition - c.sizes.trace)),
		zeros: x.Sub(c.last).Mul(x.Exp(uint64(c.sizes.length)).Sub(1).Inv()),
	}
	for _, row := range c.rows {
		p.boundary = append(p.boundary, x.Sub(row).Inv())
	}
	for _, coefficients := range c.public {
		p.public = append(p.public, at(coefficients, x))
	}
	return p
}

// ANCHOR_END: composition
