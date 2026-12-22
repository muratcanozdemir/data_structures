package symex

import (
	"errors"
	"fmt"
	"slices"

	"github.com/muratcanozdemir/data_structures/capstone/sat"
	"github.com/muratcanozdemir/data_structures/capstone/zkvm"
)

// ErrTooHard means the solver gave up on a question.
var ErrTooHard = errors.New("symex: the solver gave up")

// Limits bound an exploration. A zero field has its default.
type Limits struct {
	Steps     int // instructions of one path; zkvm.MaxSteps if zero
	Paths     int // paths followed; 1000 if zero
	Conflicts int // of the solver on one question; 100000 if zero
}

// End is how a path ended.
type End uint8

const (
	// Halted is the end a run should have.
	Halted End = iota + 1
	// BadAddress is a load or store outside the memory: no proof can be made.
	BadAddress
	// TooLong is a path cut off at the limit of steps.
	TooLong
)

func (e End) String() string {
	return [...]string{Halted: "halts", BadAddress: "bad address", TooLong: "cut off"}[e]
}

// Example is one run of a path: values that make the program take it.
type Example struct {
	Inputs, Secrets []uint32
	Outputs         []uint32 // if it halts
}

// Path is one way through a program.
type Path struct {
	End     End
	Steps   int
	Example Example

	condition []bit // all must hold
	outputs   []word
	secrets   int
}

type write struct{ address, value word }

// state is a path that is still being followed.
type state struct {
	pc, steps, secrets int
	registers          [zkvm.Registers]word
	memory             []write
	condition          []bit
}

// session holds the unknowns, which explorations of several programs share: the
// same inputs, and the same secrets in the order they are taken.
type session struct {
	c       *circuit
	limits  Limits
	inputs  []word
	secrets []word
}

// newSession makes the inputs. A nil input is unknown.
func newSession(inputs []*uint32, limits Limits) (*session, error) {
	if len(inputs) > zkvm.Registers {
		return nil, fmt.Errorf("symex: at most %d inputs", zkvm.Registers)
	}
	if limits.Steps <= 0 || limits.Steps > zkvm.MaxSteps {
		limits.Steps = zkvm.MaxSteps
	}
	if limits.Paths <= 0 {
		limits.Paths = 1000
	}
	if limits.Conflicts <= 0 {
		limits.Conflicts = 100_000
	}
	s := &session{c: newCircuit(), limits: limits}
	s.c.solver.ConflictLimit = limits.Conflicts
	for _, in := range inputs {
		if in == nil {
			s.inputs = append(s.inputs, s.c.unknown())
		} else {
			s.inputs = append(s.inputs, constant(*in))
		}
	}
	return s, nil
}

// possible reports whether the conditions can hold together. If they can, the
// solver is left with values that make them.
func (s *session) possible(condition []bit) (bool, error) {
	result := s.c.solver.Solve(condition...)
	queries.Inc(result.String())
	if result == sat.Unknown {
		return false, ErrTooHard
	}
	return result == sat.Sat, nil
}

// example reads a run from the solver's model.
func (s *session) example(secrets int, outputs []word) Example {
	read := func(words []word) []uint32 {
		out := make([]uint32, len(words))
		for i, w := range words {
			out[i] = s.c.read(w)
		}
		return out
	}
	return Example{read(s.inputs), read(s.secrets[:secrets]), read(outputs)}
}

// ANCHOR: explore

// explore follows every path of a program on which the conditions of start can
// hold. At each fork both ways join the end of the queue, so that short paths
// are finished first, whatever a long loop may be doing. It reports whether it
// saw them all to their end.
func (s *session) explore(p zkvm.Program, start []bit) (found []Path, complete bool, err error) {
	code := p.Instructions()
	first := state{condition: slices.Clone(start)}
	for i := range first.registers {
		first.registers[i] = constant(0)
		if i < len(s.inputs) {
			first.registers[i] = s.inputs[i]
		}
	}
	complete = true
	waiting := []state{first}
	for len(waiting) > 0 {
		if len(found) >= s.limits.Paths {
			return found, false, nil
		}
		st := waiting[0]
		waiting = waiting[1:]
		end := func(e End) error {
			ok, err := s.possible(st.condition)
			if err != nil || !ok {
				return err
			}
			var outputs []word
			if e == Halted {
				outputs = slices.Clone(st.registers[:p.Outputs()])
			}
			paths.Inc(e.String())
			found = append(found, Path{End: e, Steps: st.steps, condition: slices.Clip(st.condition),
				outputs: outputs, secrets: st.secrets, Example: s.example(st.secrets, outputs)})
			return nil
		}
		for running := true; running; {
			if st.steps == s.limits.Steps {
				complete = false
				if err := end(TooLong); err != nil {
					return nil, false, err
				}
				break
			}
			st.steps++
			in := code[st.pc]
			a, b := st.registers[in.A], st.registers[in.B]
			st.pc++
			switch in.Op {
			case "li":
				st.registers[in.D] = constant(in.N)
			case "mov":
				st.registers[in.D] = a
			case "add":
				st.registers[in.D] = s.c.add(a, b)
			case "sub":
				st.registers[in.D], _ = s.c.sub(a, b)
			case "mul":
				st.registers[in.D] = s.c.mul(a, b)
			case "lt":
				_, borrow := s.c.sub(a, b)
				st.registers[in.D] = flag(borrow)
			case "eq":
				st.registers[in.D] = flag(s.c.equal(a, b))
			case "jmp":
				st.pc = in.Target
			case "jz", "jnz":
				jumps := s.c.equal(a, constant(0))
				if in.Op == "jnz" {
					jumps = -jumps
				}
				ways, err := s.fork(st, jumps, in.Target)
				if err != nil {
					return nil, false, err
				}
				if running = len(ways) == 1; running {
					st = ways[0]
				} else {
					waiting = append(waiting, ways...)
				}
			case "load", "store":
				// ANCHOR_END: explore
				running, err = s.touch(&st, a, end)
				if err != nil {
					return nil, false, err
				}
				if !running {
					break
				}
				if in.Op == "store" {
					st.memory = append(slices.Clip(st.memory), write{a, b})
				} else {
					st.registers[in.D] = s.load(st.memory, a)
				}
			case "secret":
				if st.secrets == len(s.secrets) {
					s.secrets = append(s.secrets, s.c.unknown())
				}
				st.registers[in.D] = s.secrets[st.secrets]
				st.secrets++
			case "halt":
				if err := end(Halted); err != nil {
					return nil, false, err
				}
				running = false
			}
		}
	}
	return found, complete, nil
}

// ANCHOR: fork

// fork takes a branch that jumps to target if jumps holds. It returns the
// states that can go on: each way that is possible, remembering what it assumed.
// The state's own condition can hold, so if one way cannot be taken the other
// can, and nothing need be added to say so.
func (s *session) fork(st state, jumps bit, target int) ([]state, error) {
	jumped := st
	jumped.pc = target
	switch jumps {
	case yes:
		return []state{jumped}, nil
	case no:
		return []state{st}, nil
	}
	with := func(b bit) []bit { return append(slices.Clip(st.condition), b) }
	taken, err := s.possible(with(jumps))
	if err != nil {
		return nil, err
	}
	if !taken {
		return []state{st}, nil
	}
	passed, err := s.possible(with(-jumps))
	if err != nil {
		return nil, err
	}
	if !passed {
		return []state{jumped}, nil
	}
	jumped.condition, st.condition = with(jumps), with(-jumps)
	return []state{st, jumped}, nil
}

// ANCHOR_END: fork

// ANCHOR: memory

// touch ends a path, or a part of one, where an address is not in the memory.
// It reports whether the state goes on.
func (s *session) touch(st *state, address word, end func(End) error) (bool, error) {
	outside := no
	for _, b := range address[16:] { // zkvm.Addresses is 1<<16
		outside = s.c.or(outside, b)
	}
	if outside == no {
		return true, nil
	}
	kept := st.condition
	st.condition = append(slices.Clip(kept), outside)
	if err := end(BadAddress); err != nil {
		return false, err
	}
	st.condition = append(slices.Clip(kept), -outside)
	if outside == yes {
		return false, nil
	}
	return s.possible(st.condition)
}

// load is the value at an address: that of the last write there, or zero. Which
// write that is may depend on the unknowns, so it is a choice among them all.
func (s *session) load(memory []write, address word) word {
	out := constant(0)
	for _, w := range memory {
		out = s.c.choose(s.c.equal(address, w.address), w.value, out)
	}
	return out
}

// ANCHOR_END: memory

// Explore follows every path of a program. A nil input is unknown, as every
// secret is. It reports whether all paths were followed to their end: if not,
// what was not seen is not ruled out.
func Explore(p zkvm.Program, inputs []*uint32, limits Limits) ([]Path, bool, error) {
	s, err := newSession(inputs, limits)
	if err != nil {
		return nil, false, err
	}
	return s.explore(p, nil)
}
