package zkvm

import (
	"cmp"
	"errors"
	"fmt"
	"math/bits"
	"slices"

	"github.com/muratcanozdemir/data_structures/capstone/stark"
)

const (
	// MaxSteps is the longest run that can be proved here.
	MaxSteps = 1 << 13
	// minLength keeps short runs from being told apart by their length.
	minLength = 1 << 6
)

// access is what one step did with memory. A step that does not load or store
// reads address zero, so that every row looks alike.
type access struct {
	address, value, clock stark.Elem
	write                 stark.Elem
}

// step is the machine before an instruction, and what that instruction found.
type step struct {
	pc        int
	registers [Registers]uint32
	a, b      uint32
	result    uint32
	flag      stark.Elem // a carry, a borrow, or "a is zero"
	inverse   stark.Elem
	low, high uint32 // the numbers whose bits show their range
	memory    access
}

// machine runs a program one step at a time.
type machine struct {
	program Program
	secrets []uint32
	memory  map[uint32]uint32
	step    step
}

func (m *machine) run() error {
	s := &m.step
	in := m.program.code[s.pc]
	s.a, s.b = s.registers[in.a], s.registers[in.b]
	s.result, s.flag, s.inverse, s.low, s.high = 0, 0, 0, 0, 0
	s.memory = access{value: stark.Elem(m.memory[0]), clock: s.memory.clock}
	switch in.op {
	case li:
		s.result = in.n
	case mov:
		s.result = s.a
	case add:
		sum, carry := bits.Add32(s.a, s.b, 0)
		s.result, s.low, s.flag = sum, sum, stark.Elem(carry)
	case sub, lt:
		difference, borrow := bits.Sub32(s.a, s.b, 0)
		s.low, s.flag = difference, stark.Elem(borrow)
		if s.result = difference; in.op == lt {
			s.result = borrow
		}
	case mul:
		s.high, s.low = bits.Mul32(s.a, s.b)
		s.result = s.low
		s.inverse = stark.Elem(1<<32 - 1 - s.high).Inv()
	case eq:
		s.inverse = stark.Elem(s.a).Sub(stark.Elem(s.b)).Inv()
		if s.a == s.b {
			s.result = 1
		}
	case jz, jnz:
		s.inverse = stark.Elem(s.a).Inv()
		if s.a == 0 {
			s.flag = 1
		}
	case load, store:
		if s.a >= Addresses {
			return fmt.Errorf("zkvm: no address %d", s.a)
		}
		s.low = s.a
		s.memory.address = stark.Elem(s.a)
		if in.op == store {
			m.memory[s.a] = s.b
			s.memory.write = 1
		} else {
			s.result = m.memory[s.a]
		}
		s.memory.value = stark.Elem(m.memory[s.a])
	case secret:
		if len(m.secrets) == 0 {
			return errors.New("zkvm: the program wants more secrets")
		}
		s.result, s.low, m.secrets = m.secrets[0], m.secrets[0], m.secrets[1:]
	}
	return nil
}

// advance moves to the state that the next instruction starts from.
func (m *machine) advance() {
	s := &m.step
	in := m.program.code[s.pc]
	if in.writes() {
		s.registers[in.d] = s.result
	}
	switch {
	case in.op == halt:
	case in.op == jmp, in.op == jz && s.flag == 1, in.op == jnz && s.flag == 0:
		s.pc = in.target
	default:
		s.pc++
	}
	s.memory.clock++
}

// execute runs a program until it halts, then stays halted until the number of
// steps is a power of two.
func (p Program) execute(inputs, secrets []uint32) ([]step, error) {
	if len(inputs) > Registers {
		return nil, fmt.Errorf("zkvm: at most %d inputs", Registers)
	}
	m := &machine{program: p, secrets: secrets, memory: map[uint32]uint32{}}
	copy(m.step.registers[:], inputs)
	var steps []step
	for {
		if err := m.run(); err != nil {
			return nil, err
		}
		steps = append(steps, m.step)
		if p.code[m.step.pc].op == halt && len(steps) >= minLength && bits.OnesCount(uint(len(steps))) == 1 {
			return steps, nil
		}
		if len(steps) == MaxSteps {
			return nil, fmt.Errorf("zkvm: no halt within %d steps", MaxSteps)
		}
		m.advance()
	}
}

// Run runs a program, with the inputs in the first registers, and returns its
// outputs.
func (p Program) Run(inputs, secrets []uint32) ([]uint32, error) {
	steps, err := p.execute(inputs, secrets)
	if err != nil {
		return nil, err
	}
	return p.out(steps), nil
}

// out is the registers a finished run shows.
func (p Program) out(steps []step) []uint32 {
	registers := steps[len(steps)-1].registers
	return registers[:p.outputs]
}

// sorted is the memory accesses by address, and in time order at each.
func sorted(steps []step) []access {
	out := make([]access, len(steps))
	for i, s := range steps {
		out[i] = s.memory
	}
	slices.SortFunc(out, func(x, y access) int {
		return cmp.Or(cmp.Compare(x.address, y.address), cmp.Compare(x.clock, y.clock))
	})
	return out
}
