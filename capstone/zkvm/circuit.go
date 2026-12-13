package zkvm

import (
	"crypto/sha256"
	"fmt"
	"slices"

	"github.com/muratcanozdemir/data_structures/capstone/stark"
)

// ANCHOR: layout

// The columns of the trace, after one for each instruction of the program: the
// row at which the machine is at instruction i has a one in column i.
const (
	registers = 0
	operandA  = registers + Registers // the registers the instruction reads
	operandB  = operandA + 1
	result    = operandB + 1 // what it writes
	flag      = result + 1
	inverse   = flag + 1
	lowBits   = inverse + 1 // 32 columns: a number, bit by bit
	highBits  = lowBits + 32

	address = highBits + 32 // this step's memory access
	value   = address + 1
	write   = value + 1

	sortedAddress = write + 1 // the same accesses, by address and then time
	sortedValue   = sortedAddress + 1
	sortedClock   = sortedValue + 1
	sortedWrite   = sortedClock + 1
	sameAddress   = sortedWrite + 1 // as the row before
	gapBits       = sameAddress + 1 // 16 columns

	width = gapBits + 16 // apart from the instruction columns
)

// The public columns.
const (
	clock = iota
	isFirst
	isBeforeLast
	publicWidth
)

// ANCHOR_END: layout

const two32 = stark.Elem(1 << 32)

// trace lays the steps of a run out as rows.
func (p Program) trace(steps []step) [][]stark.Elem {
	return p.lay(steps, sorted(steps))
}

// lay puts the steps in rows, beside their memory accesses in the given order.
func (p Program) lay(steps []step, ordered []access) [][]stark.Elem {
	n := len(p.code)
	rows := make([][]stark.Elem, len(steps))
	for i, s := range steps {
		row := make([]stark.Elem, n+width)
		rows[i] = row
		row[s.pc] = 1
		c := row[n:]
		for k, r := range s.registers {
			c[registers+k] = stark.Elem(r)
		}
		c[operandA], c[operandB], c[result] = stark.Elem(s.a), stark.Elem(s.b), stark.Elem(s.result)
		c[flag], c[inverse] = s.flag, s.inverse
		for k := range 32 {
			c[lowBits+k] = stark.Elem(s.low >> k & 1)
			c[highBits+k] = stark.Elem(s.high >> k & 1)
		}
		c[address], c[value], c[write] = s.memory.address, s.memory.value, s.memory.write

		o := ordered[i]
		c[sortedAddress], c[sortedValue] = o.address, o.value
		c[sortedClock], c[sortedWrite] = o.clock, o.write
		if i == 0 {
			continue
		}
		before := ordered[i-1]
		gap := o.address - before.address - 1
		if o.address == before.address {
			c[sameAddress], gap = 1, o.clock-before.clock-1
		}
		for k := range 16 {
			rows[i-1][n+gapBits+k] = gap >> k & 1
		}
	}
	return rows
}

// ANCHOR: constraints

// constraints are zero between every row and the next of a true run. None has
// more than three of the trace's or public values multiplied together.
func (p Program) constraints(row, next, public []stark.Elem) []stark.Elem {
	n := len(p.code)
	at, atNext := row[:n], next[:n]
	c, d := row[n:], next[n:]
	out := make([]stark.Elem, 0, 256)
	zero := func(x stark.Elem) { out = append(out, x) }
	boolean := func(x stark.Elem) { zero(x.Mul(x.Sub(1))) }
	number := func(columns []stark.Elem) (sum stark.Elem) {
		for _, column := range slices.Backward(columns) {
			sum = sum.Add(sum).Add(column)
		}
		return sum
	}
	for k := range 32 {
		boolean(c[lowBits+k])
		boolean(c[highBits+k])
	}
	low, high := number(c[lowBits:lowBits+32]), number(c[highBits:highBits+32])

	// Which instruction: exactly one, on the next row. The first row is fixed
	// by a boundary.
	var count, place stark.Elem
	for i := range n {
		boolean(atNext[i])
		count = count.Add(atNext[i])
		place = place.Add(atNext[i].Mul(stark.Elem(i)))
	}
	zero(count.Sub(1))

	var is [halt + 1]stark.Elem // is each opcode the one here
	var readA, readB, target, immediate stark.Elem
	var writes [Registers]stark.Elem
	for i, in := range p.code {
		s := at[i]
		is[in.op] = is[in.op].Add(s)
		readA = readA.Add(s.Mul(c[registers+in.a]))
		readB = readB.Add(s.Mul(c[registers+in.b]))
		immediate = immediate.Add(s.Mul(stark.Elem(in.n)))
		if in.writes() {
			writes[in.d] = writes[in.d].Add(s)
		}
		// Where to go from here.
		following := stark.Elem(i + 1)
		jump := stark.Elem(in.target).Sub(following)
		switch in.op {
		case jmp:
			following = stark.Elem(in.target)
		case jz:
			following = following.Add(c[flag].Mul(jump))
		case jnz:
			following = following.Add(stark.Elem(1).Sub(c[flag]).Mul(jump))
		case halt:
			following = stark.Elem(i)
		}
		target = target.Add(s.Mul(following))
	}
	zero(place.Sub(target))
	zero(c[operandA].Sub(readA))
	zero(c[operandB].Sub(readB))

	// What the instruction computes.
	a, b, r := c[operandA], c[operandB], c[result]
	zero(is[li].Mul(r.Sub(immediate))) // immediate is a public choice times a number
	zero(is[mov].Mul(r.Sub(a)))
	zero(is[add].Mul(a.Add(b).Sub(low).Sub(c[flag].Mul(two32))))
	zero(is[add].Mul(r.Sub(low)))
	zero(is[sub].Add(is[lt]).Mul(a.Sub(b).Add(c[flag].Mul(two32)).Sub(low)))
	zero(is[sub].Mul(r.Sub(low)))
	zero(is[lt].Mul(r.Sub(c[flag])))
	boolean(c[flag])
	zero(is[mul].Mul(a.Mul(b).Sub(low).Sub(high.Mul(two32))))
	// The product is below P, but low + 2^32*high need not be: the one other
	// way to meet the line above has all ones in high.
	zero(is[mul].Mul(two32.Sub(1).Sub(high).Mul(c[inverse]).Sub(1)))
	zero(is[mul].Mul(r.Sub(low)))
	difference := a.Sub(b)
	zero(is[eq].Mul(r.Sub(stark.Elem(1).Sub(difference.Mul(c[inverse])))))
	zero(is[eq].Mul(difference.Mul(r)))
	jumps := is[jz].Add(is[jnz])
	zero(jumps.Mul(c[flag].Sub(stark.Elem(1).Sub(a.Mul(c[inverse])))))
	zero(jumps.Mul(a.Mul(c[flag])))
	zero(is[secret].Mul(r.Sub(low))) // any number of 32 bits

	// Only the register written changes.
	for k := range Registers {
		zero(d[registers+k].Sub(c[registers+k]).Sub(writes[k].Mul(r.Sub(c[registers+k]))))
	}

	// Memory, as this step used it. An address has 16 bits.
	memory := is[load].Add(is[store])
	zero(memory.Mul(c[address].Sub(a)))
	zero(memory.Mul(a.Sub(number(c[lowBits : lowBits+16]))))
	zero(stark.Elem(1).Sub(memory).Mul(c[address]))
	zero(c[write].Sub(is[store]))
	zero(is[store].Mul(c[value].Sub(b)))
	zero(is[load].Mul(c[value].Sub(r)))

	// The same accesses in order. Each row has a later time at the same
	// address, or a later address, the difference being small and not negative.
	// A read gives what the row before left there, or zero at a new address.
	gap := number(c[gapBits : gapBits+16]).Add(1)
	same, moved := d[sameAddress], stark.Elem(1).Sub(d[sameAddress])
	step := d[sortedAddress].Sub(c[sortedAddress])
	for k := range 16 {
		boolean(c[gapBits+k])
	}
	zero(same.Mul(step))
	zero(same.Mul(d[sortedClock].Sub(c[sortedClock]).Sub(gap)))
	zero(moved.Mul(step.Sub(gap)))
	reads := stark.Elem(1).Sub(d[sortedWrite])
	zero(same.Mul(reads).Mul(d[sortedValue].Sub(c[sortedValue])))
	zero(moved.Mul(reads).Mul(d[sortedValue]))
	zero(public[isFirst].Mul(stark.Elem(1).Sub(c[sortedWrite])).Mul(c[sortedValue]))

	// The run has halted by the end. (No rule above looks at the last row's
	// memory access. It can be anything: nothing comes after it to read it.)
	zero(public[isBeforeLast].Mul(stark.Elem(1).Sub(p.halts(atNext))))
	return out
}

// halts is one if the row is at a halt.
func (p Program) halts(at []stark.Elem) (sum stark.Elem) {
	for i, x := range at {
		if p.code[i].op == halt {
			sum = sum.Add(x)
		}
	}
	return sum
}

// ANCHOR_END: constraints

// ANCHOR: permutation

// permutation shows that the sorted accesses are the accesses made, in another
// order. Each access is squeezed into one number with a random β, and the
// product over all rows of (γ - made) / (γ - sorted) is one for a random γ only
// if both are the same numbers, however ordered.
func (p Program) permutation() *stark.Extra {
	n := len(p.code)
	// factor is γ minus the access in four columns of a row.
	factor := func(row []stark.Elem, random []stark.Ext, address, value, write int, clock stark.Elem) stark.Ext {
		beta, gamma := random[0], random[1]
		squared := beta.Mul(beta)
		packed := stark.Ext{A: row[n+address]}.
			Add(beta.Scale(row[n+value])).
			Add(squared.Scale(clock)).
			Add(squared.Mul(beta).Scale(row[n+write]))
		return gamma.Sub(packed)
	}
	return &stark.Extra{
		Width: 2, Challenges: 2,
		Columns: func(trace [][]stark.Elem, random []stark.Ext) [][]stark.Elem {
			out := make([][]stark.Elem, len(trace))
			product := stark.Ext{A: 1}
			for i, row := range trace {
				made := factor(row, random, address, value, write, stark.Elem(i))
				inOrder := factor(row, random, sortedAddress, sortedValue, sortedWrite, row[n+sortedClock])
				product = product.Mul(made).Mul(inOrder.Inv())
				out[i] = []stark.Elem{product.A, product.B}
			}
			return out
		},
		Transition: func(row, next, extra, nextExtra, public []stark.Elem, random []stark.Ext) []stark.Ext {
			z, after := stark.Ext{A: extra[0], B: extra[1]}, stark.Ext{A: nextExtra[0], B: nextExtra[1]}
			made := factor(row, random, address, value, write, public[clock])
			inOrder := factor(row, random, sortedAddress, sortedValue, sortedWrite, row[n+sortedClock])
			nextMade := factor(next, random, address, value, write, public[clock].Add(1))
			nextInOrder := factor(next, random, sortedAddress, sortedValue, sortedWrite, next[n+sortedClock])
			return []stark.Ext{
				z.Mul(inOrder).Sub(made).Scale(public[isFirst]),
				after.Mul(nextInOrder).Sub(z.Mul(nextMade)),
			}
		},
	}
}

// ANCHOR_END: permutation

// ANCHOR: air

// air describes the runs of a program of one length, from these inputs to these
// outputs.
func (p Program) air(length int, inputs, outputs []uint32) stark.AIR {
	n := len(p.code)
	public := make([][]stark.Elem, publicWidth)
	for i := range public {
		public[i] = make([]stark.Elem, length)
	}
	for row := range length {
		public[clock][row] = stark.Elem(row)
	}
	public[isFirst][0] = 1
	public[isBeforeLast][length-2] = 1

	// The product of the permutation ends at one; the run starts at the first
	// instruction, with the inputs.
	boundary := []stark.Boundary{
		{Row: length - 1, Column: n + width, Value: 1},
		{Row: length - 1, Column: n + width + 1, Value: 0},
	}
	for i := range n {
		var first stark.Elem
		if i == 0 {
			first = 1
		}
		boundary = append(boundary, stark.Boundary{Row: 0, Column: i, Value: first})
	}
	for k := range Registers {
		var in uint32
		if k < len(inputs) {
			in = inputs[k]
		}
		boundary = append(boundary, stark.Boundary{Row: 0, Column: n + registers + k, Value: stark.Elem(in)})
		if k < p.outputs {
			boundary = append(boundary,
				stark.Boundary{Row: length - 1, Column: n + registers + k, Value: stark.Elem(outputs[k])})
		}
	}
	// The name stands for the constraints, which depend on the program.
	name := fmt.Sprintf("zkvm %x", sha256.Sum256(fmt.Appendf(nil, "%+v", p)))
	return stark.AIR{Name: name, Width: n + width, Degree: 3, Transition: p.constraints,
		Public: public, Boundary: boundary, Extra: p.permutation()}
}

// ANCHOR_END: air
