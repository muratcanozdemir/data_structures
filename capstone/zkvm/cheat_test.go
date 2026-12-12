package zkvm

import (
	"slices"
	"testing"

	"github.com/muratcanozdemir/data_structures/capstone/stark"
)

// A forgery is a prover that gets something wrong on purpose and everything
// else right. There is one, at least, for every rule: without the rule, the
// forgery passes.
type forgery struct {
	source string
	// before and after change the machine around each step.
	before, after func(i int, m *machine)
	// order rearranges the sorted memory accesses, and rows edits the trace.
	order func([]access) []access
	rows  func(c cells)
}

// cells edits a trace by the columns' names.
type cells struct {
	p    Program
	rows [][]stark.Elem
}

func (c cells) set(row, column int, v stark.Elem) { c.rows[row][len(c.p.code)+column] = v }
func (c cells) get(row, column int) stark.Elem    { return c.rows[row][len(c.p.code)+column] }

// bits writes a number's 32 bits.
func (c cells) bits(row, column int, v uint32) {
	for k := range 32 {
		c.set(row, column+k, stark.Elem(v>>k&1))
	}
}

// both makes the step at row run two li instructions, i and j, and fixes up the
// rows that follow, which go on from instruction i+j+2.
func (c cells) both(row, i, j int, sum stark.Elem) {
	c.rows[row][i], c.rows[row][j] = 1, 1
	c.set(row, result, sum)
	n, next := len(c.p.code), i+j+2
	for r := row + 1; r < len(c.rows); r++ {
		at := min(next+r-row-1, n-1)
		clear(c.rows[r][:n])
		c.rows[r][at] = 1
		for k := range Registers {
			c.set(r, registers+k, 0)
		}
		for k, in := range c.p.code {
			// What has been written by the time row r is reached.
			if in.op == li && (k < row || k >= next && k < at) {
				c.set(r, registers+in.d, stark.Elem(in.n))
			}
		}
		c.set(r, registers+c.p.code[i].d, sum)
		c.set(r, registers+c.p.code[j].d, sum)
		if in := c.p.code[at]; in.op == li {
			c.set(r, result, stark.Elem(in.n))
		} else {
			c.set(r, result, 0)
		}
	}
}

// lie makes the step at row write v to a register, and leaves it there.
func (c cells) lie(row, register int, v stark.Elem) {
	c.set(row, result, v)
	for i := row + 1; i < len(c.rows); i++ {
		c.set(i, registers+register, v)
	}
}

func (f forgery) build(t *testing.T) (Program, [][]stark.Elem) {
	t.Helper()
	p := parse(t, f.source)
	m := &machine{program: p, secrets: []uint32{77}, memory: map[uint32]uint32{}}
	var steps []step
	for i := 0; ; i++ {
		if f.before != nil {
			f.before(i, m)
		}
		if err := m.run(); err != nil {
			t.Fatal(err)
		}
		if f.after != nil {
			f.after(i, m)
		}
		steps = append(steps, m.step)
		if len(steps) == minLength {
			break
		}
		m.advance()
	}
	order := sorted(steps)
	if f.order != nil {
		order = f.order(order)
	}
	c := cells{p, p.lay(steps, order)}
	if f.rows != nil {
		f.rows(c)
	}
	return p, c.rows
}

func at(step int, change func(m *machine)) func(int, *machine) {
	return func(i int, m *machine) {
		if i == step {
			change(m)
		}
	}
}

// stored puts 7 at address 1 in step 2 and reads it back in step 3.
const stored = "li r1, 1\nli r2, 7\nstore r1, r2\nload r3, r1"

// Step 3's access comes to be, in time order, after step 2's. These put it
// before, so that it can read the zero that was there, and fix up the columns
// that say so. gap is what the row before the pair claims separates the two.
func stale(gap func(c cells, row int)) forgery {
	return forgery{
		source: stored,
		after: at(3, func(m *machine) {
			m.step.result, m.step.memory.value = 0, 0
		}),
		order: func(a []access) []access {
			i := slices.IndexFunc(a, func(x access) bool { return x.address == 1 })
			a[i], a[i+1] = a[i+1], a[i]
			return a
		},
		rows: func(c cells) {
			// The load is now the first at address 1, and the store follows.
			row := slices.IndexFunc(c.rows, func(r []stark.Elem) bool { return r[len(c.p.code)+sortedAddress] == 1 })
			c.set(row+1, sameAddress, 1)
			for k := range 16 {
				c.set(row, gapBits+k, 0)
			}
			gap(c, row)
		},
	}
}

var forgeries = map[string]forgery{
	// Results that are wrong but agree with their own bits.
	"another number than the one written": {source: "li r1, 1", after: at(0, func(m *machine) { m.step.result = 2 })},
	"a copy that differs":                 {source: "li r1, 1\nmov r2, r1", after: at(1, func(m *machine) { m.step.result = 2 })},
	"the first operand": {source: "li r1, 1\nmov r2, r1", after: at(1, func(m *machine) {
		m.step.a, m.step.result = 100, 100
	})},
	"a wrong sum": {source: "li r1, 1\nadd r2, r1, r1", after: at(1, func(m *machine) {
		m.step.result, m.step.low = 99, 99
	})},
	"a wrong difference": {source: "li r1, 1\nsub r2, r1, r1", after: at(1, func(m *machine) {
		m.step.result, m.step.low = 9, 9
	})},
	"a wrong product": {source: "li r1, 3\nmul r2, r1, r1", after: at(1, func(m *machine) {
		m.step.result, m.step.low = 8, 8
	})},
	"a secret wider than 32 bits": {source: "secret r1\nli r1, 0", rows: func(c cells) {
		c.lie(0, 1, 1<<40)
		c.bits(0, lowBits, 0)
		c.set(0, lowBits, 1<<40) // one "bit" holding it all
		for i := 2; i < len(c.rows); i++ {
			c.set(i, registers+1, 0)
		}
	}},
	"a secret unlike its bits": {source: "secret r1\nli r1, 0", rows: func(c cells) {
		c.set(0, result, 1<<40)
		c.set(1, registers+1, 1<<40)
	}},
	"a product with a wide high half": {source: "li r1, 3\nli r2, 5\nmul r3, r1, r2", rows: func(c cells) {
		high := stark.Elem(15 - 7).Mul(two32.Inv())
		c.lie(2, 3, 7)
		c.bits(2, lowBits, 7)
		c.bits(2, highBits, 0)
		c.set(2, highBits, high)
		c.set(2, inverse, two32.Sub(1).Sub(high).Inv())
	}},
	"half of each of two instructions": {
		source: "li r2, 0\nli r1, 5\nli r1, 9\nli r2, 0\nli r1, 0",
		rows: func(c cells) {
			half := stark.Elem(2).Inv()
			c.rows[1][0], c.rows[1][1], c.rows[1][2] = half, 0, half
			value := stark.Elem(9).Mul(half)
			c.set(1, result, value)
			// Both registers move half way to it.
			r1, r2 := value.Mul(half), value.Mul(half)
			c.set(2, registers+1, r1)
			c.set(2, registers+2, r2)
			c.set(3, registers+2, r2)
		}},
	// Two instructions at once write the sum of what each would, to both of
	// their registers, and go to the sum of where each would.
	"two instructions at once": {source: "li r2, 5\nli r1, 1\nli r3, 1\nli r4, 1", rows: func(c cells) {
		c.both(1, 0, 1, 6)
	}},
	"two instructions on the first row": {source: "li r1, 5\nli r2, 7\nli r3, 1", rows: func(c cells) {
		c.both(0, 0, 1, 12)
	}},
	"an instruction skipped": {source: "li r1, 1\nli r2, 2\nli r3, 3", before: at(1, func(m *machine) { m.step.pc = 2 })},
	"the second operand": {source: "li r1, 1\nadd r2, r1, r1", after: at(1, func(m *machine) {
		m.step.b, m.step.result, m.step.low = 100, 101, 101
	})},
	"a sum unlike its bits": {source: "li r1, 1\nadd r2, r1, r1", after: at(1, func(m *machine) { m.step.result = 99 })},
	"a carry that is no bit": {source: "li r1, 1\nadd r2, r1, r1", after: at(1, func(m *machine) {
		m.step.result, m.step.low, m.step.flag = 7, 7, stark.Elem(2).Sub(7).Mul(two32.Inv())
	})},
	"a difference unlike its bits": {source: "li r1, 1\nsub r2, r1, r1", after: at(1, func(m *machine) { m.step.result = 9 })},
	"a comparison unlike its borrow": {source: "li r1, 1\nlt r2, r1, r1", after: at(1, func(m *machine) {
		m.step.result = 1
	})},
	"a product unlike its bits": {source: "li r1, 3\nmul r2, r1, r1", after: at(1, func(m *machine) { m.step.result = 8 })},
	// 2*2 = 4 is also, in the field, 5 + (2^32-1)*2^32.
	"a product plus the modulus": {source: "li r1, 2\nmul r2, r1, r1", after: at(1, func(m *machine) {
		m.step.result, m.step.low, m.step.high, m.step.inverse = 5, 5, 1<<32-1, 0
	})},
	"equal when they are": {source: "li r1, 1\neq r2, r1, r1", after: at(1, func(m *machine) { m.step.result = 0 })},
	"equal when they are not": {source: "li r1, 1\neq r2, r1, r0", after: at(1, func(m *machine) {
		m.step.result, m.step.inverse = 1, 0
	})},
	"a jump not taken": {source: "jz r0, a\nli r1, 1\na:", after: at(0, func(m *machine) {
		m.step.flag = 0
	})},
	"a jump wrongly taken": {source: "li r1, 1\njz r1, a\nli r2, 1\na:", after: at(1, func(m *machine) {
		m.step.flag, m.step.inverse = 1, 0
	})},
	"a store elsewhere": {source: stored, after: at(2, func(m *machine) {
		m.step.memory.address = 9
		delete(m.memory, 1)
	})},
	"an address past the last": {source: "li r1, 65536\nstore r1, r1",
		before: at(1, func(m *machine) { m.step.registers[1] = 5 }),
		after: at(1, func(m *machine) {
			s := &m.step
			s.registers[1], s.a, s.b, s.low = 65536, 65536, 65536, 65536
			s.memory.address, s.memory.value = 65536, 65536
		})},
	"memory touched by an addition": {source: "add r1, r0, r0", after: at(0, func(m *machine) {
		m.step.memory.address = 9
	})},
	"a load that writes": {source: "li r1, 1\nload r2, r1", after: at(1, func(m *machine) {
		m.step.result, m.step.memory.value, m.step.memory.write = 5, 5, 1
	})},
	"a store of something else": {source: stored, after: at(2, func(m *machine) {
		m.step.memory.value, m.memory[1] = 8, 8
	})},
	"a load of something else": {source: stored, after: at(3, func(m *machine) { m.step.result = 8 })},
	"a value nobody wrote": {source: "li r1, 1\nload r2, r1", after: at(1, func(m *machine) {
		m.step.result, m.step.memory.value = 5, 5
	})},
	"an old value": {source: stored, after: at(3, func(m *machine) {
		m.step.result, m.step.memory.value = 0, 0
	})},
	"memory that did not start at zero": {source: "load r2, r0", after: func(i int, m *machine) {
		m.step.memory.value = 5
		if i == 0 {
			m.step.result = 5
		}
	}},
	// The sorted list says other than what was done.
	"another list": {source: "li r1, 1\nload r2, r1",
		after: at(1, func(m *machine) { m.step.result, m.step.memory.value = 5, 5 }),
		order: func(a []access) []access {
			a[slices.IndexFunc(a, func(x access) bool { return x.address == 1 })].value = 0
			return a
		}},
	"two addresses taken for one": {source: "li r1, 1\nli r2, 7\nstore r1, r2\nli r3, 2\nload r4, r3",
		after: at(4, func(m *machine) { m.step.result, m.step.memory.value = 7, 7 }),
		rows: func(c cells) {
			row := slices.IndexFunc(c.rows, func(r []stark.Elem) bool { return r[len(c.p.code)+sortedAddress] == 2 })
			c.set(row, sameAddress, 1)
			gap := c.get(row, sortedClock) - c.get(row-1, sortedClock) - 1
			for k := range 16 {
				c.set(row-1, gapBits+k, gap>>k&1)
			}
		}},
	"time run backwards": stale(func(cells, int) {}),
	"a gap that is no number": stale(func(c cells, row int) {
		c.set(row, gapBits, c.get(row+1, sortedClock).Sub(c.get(row, sortedClock)).Sub(1))
	}),
	"an address visited twice": {source: "li r1, 1\nli r2, 7\nstore r1, r2\nli r3, 2\nload r4, r3\nload r5, r1",
		after: at(5, func(m *machine) { m.step.result, m.step.memory.value = 0, 0 }),
		order: func(a []access) []access {
			// Address 1, then 2, then 1 again as if it were new.
			i := slices.IndexFunc(a, func(x access) bool { return x.address == 1 })
			a[i+1], a[i+2] = a[i+2], a[i+1]
			return a
		}},
	"stopping early": {source: "li r0, 100\nli r1, 1\na:\nsub r0, r0, r1\njnz r0, a"},
	"a changed register": {source: "li r1, 1", rows: func(c cells) {
		for i := 5; i < len(c.rows); i++ {
			c.set(i, registers+3, 9)
		}
	}},
}

func TestForgeries(t *testing.T) {
	for name, f := range forgeries {
		p, rows := f.build(t)
		if p.check(rows, nil) == nil {
			t.Errorf("%s: passed", name)
		}
		// The same program, honestly run, does pass (unless it cannot be run).
		if steps, err := p.execute(nil, []uint32{77}); err == nil {
			if err := p.check(p.trace(steps), nil); err != nil {
				t.Errorf("%s: the honest run: %v", name, err)
			}
		}
	}
}

// The running product must be held to its rules too: here the list does not
// match, and the product is simply declared to end at one.
func TestProductCannotBeDeclared(t *testing.T) {
	f := forgeries["another list"]
	p, rows := f.build(t)
	var outputs [Registers]uint32
	outputs[1], outputs[2] = 1, 5
	air := p.air(len(rows), nil, outputs)
	honest := air.Extra.Columns
	for _, from := range []int{0, len(rows) - 1} {
		air.Extra.Columns = func(trace [][]stark.Elem, random []stark.Ext) [][]stark.Elem {
			out := honest(trace, random)
			for i := from; i < len(out); i++ {
				out[i] = []stark.Elem{1, 0}
			}
			return out
		}
		if stark.Check(air, rows) == nil {
			t.Errorf("declared from row %d: passed", from)
		}
	}
	// Nor can it start wherever makes it end at one.
	air.Extra.Columns = func(trace [][]stark.Elem, random []stark.Ext) [][]stark.Elem {
		out := honest(trace, random)
		last := out[len(out)-1]
		start := stark.Ext{A: last[0], B: last[1]}.Inv()
		for i, z := range out {
			scaled := start.Mul(stark.Ext{A: z[0], B: z[1]})
			out[i] = []stark.Elem{scaled.A, scaled.B}
		}
		return out
	}
	if stark.Check(air, rows) == nil {
		t.Error("starting elsewhere: passed")
	}
}
