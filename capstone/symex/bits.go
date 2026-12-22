package symex

import (
	"slices"

	"github.com/muratcanozdemir/data_structures/capstone/sat"
)

// bit is a literal of the solver: a variable, or its negation.
type bit = int

// Variable 1 is made true, so that the constants are literals like any other.
const (
	yes bit = 1
	no  bit = -1
)

// word is 32 bits, the lowest first.
type word [32]bit

type gate struct {
	xor  bool
	a, b bit
}

// circuit makes formulas as gates. Each gate gets a variable, with the clauses
// that tie it to its inputs.
type circuit struct {
	solver *sat.Solver
	vars   int
	gates  map[gate]bit
}

func newCircuit() *circuit {
	c := &circuit{solver: sat.New(), vars: 1, gates: map[gate]bit{}}
	c.solver.AddClause(yes)
	return c
}

func (c *circuit) variable() bit {
	c.vars++
	return c.vars
}

// ANCHOR: gates

// and is true when both are. Where the answer is plain no gate is made, and a
// gate asked for twice is made once. So what is known stays known: arithmetic
// on constants makes no gates at all.
func (c *circuit) and(a, b bit) bit {
	switch {
	case a == no || b == no || a == -b:
		return no
	case a == yes || a == b:
		return b
	case b == yes:
		return a
	}
	key := gate{false, min(a, b), max(a, b)}
	v, ok := c.gates[key]
	if !ok {
		v = c.variable()
		c.gates[key] = v
		c.solver.AddClause(-v, a)
		c.solver.AddClause(-v, b)
		c.solver.AddClause(v, -a, -b)
	}
	return v
}

func (c *circuit) or(a, b bit) bit { return -c.and(-a, -b) }

// xor is true when the two differ.
func (c *circuit) xor(a, b bit) bit {
	switch {
	case a == b:
		return no
	case a == -b:
		return yes
	case a == yes || a == no:
		a, b = b, a
		fallthrough
	case b == yes || b == no:
		if b == yes {
			return -a
		}
		return a
	}
	// Negating an input negates the result, so one gate serves all four signs.
	flip := (a < 0) != (b < 0)
	a, b = max(a, -a), max(b, -b)
	key := gate{true, min(a, b), max(a, b)}
	v, ok := c.gates[key]
	if !ok {
		v = c.variable()
		c.gates[key] = v
		c.solver.AddClause(-v, a, b)
		c.solver.AddClause(-v, -a, -b)
		c.solver.AddClause(v, -a, b)
		c.solver.AddClause(v, a, -b)
	}
	if flip {
		return -v
	}
	return v
}

// ANCHOR_END: gates

// either is a if s, and b if not.
func (c *circuit) either(s, a, b bit) bit {
	if a == b {
		return a
	}
	return c.or(c.and(s, a), c.and(-s, b))
}

func constant(n uint32) word {
	var w word
	for i := range w {
		w[i] = no
		if n>>i&1 == 1 {
			w[i] = yes
		}
	}
	return w
}

// value is the number a word is, if all its bits are known.
func (w word) value() (uint32, bool) {
	var n uint32
	for i, b := range w {
		switch b {
		case yes:
			n |= 1 << i
		case no:
		default:
			return 0, false
		}
	}
	return n, true
}

func (c *circuit) unknown() word {
	var w word
	for i := range w {
		w[i] = c.variable()
	}
	return w
}

// canonical puts the operands of an operation that can swap them in one order,
// so that a+b and b+a are the same gates and need no proof to be equal.
func canonical(a, b word) (word, word) {
	if slices.Compare(a[:], b[:]) > 0 {
		return b, a
	}
	return a, b
}

// ANCHOR: words

// sum is a+b+carry and the carry out of it: a full adder for each bit.
func (c *circuit) sum(a, b word, carry bit) (word, bit) {
	var out word
	for i := range out {
		half := c.xor(a[i], b[i])
		out[i] = c.xor(half, carry)
		carry = c.or(c.and(a[i], b[i]), c.and(carry, half))
	}
	return out, carry
}

func (c *circuit) add(a, b word) word {
	a, b = canonical(a, b)
	out, _ := c.sum(a, b, no)
	return out
}

// sub is a-b, which is a + not b + 1, and the borrow: whether a < b.
func (c *circuit) sub(a, b word) (word, bit) {
	for i := range b {
		b[i] = -b[i]
	}
	out, carry := c.sum(a, b, yes)
	return out, -carry
}

// mul is the low half of a*b, by long multiplication.
func (c *circuit) mul(a, b word) word {
	a, b = canonical(a, b)
	total := constant(0)
	for i := range b {
		shifted := constant(0)
		for j := i; j < 32; j++ {
			shifted[j] = c.and(a[j-i], b[i])
		}
		total, _ = c.sum(total, shifted, no)
	}
	return total
}

func (c *circuit) equal(a, b word) bit {
	a, b = canonical(a, b)
	all := yes
	for i := range a {
		all = c.and(all, -c.xor(a[i], b[i]))
	}
	return all
}

// ANCHOR_END: words

func (c *circuit) choose(s bit, a, b word) word {
	for i := range a {
		a[i] = c.either(s, a[i], b[i])
	}
	return a
}

// flag is the word 1 or 0.
func flag(b bit) word {
	w := constant(0)
	w[0] = b
	return w
}

// read is what a word is in the solver's last model. A variable in no clause
// may be anything, and is read as 0.
func (c *circuit) read(w word) uint32 {
	var n uint32
	for i, b := range w {
		set, err := c.solver.Value(max(b, -b))
		if err != nil {
			set = false
		}
		if set == (b > 0) {
			n |= 1 << i
		}
	}
	return n
}
