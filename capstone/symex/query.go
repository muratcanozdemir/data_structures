package symex

import (
	"errors"
	"slices"

	"github.com/muratcanozdemir/data_structures/capstone/zkvm"
)

// ANCHOR: find

// Find looks for a run that halts with the wanted outputs, in order from the
// first; a nil one may be anything. It returns nil if there is none, which is
// certain only if the second result is true.
func Find(p zkvm.Program, inputs, want []*uint32, limits Limits) (*Example, bool, error) {
	if len(want) > p.Outputs() {
		return nil, false, errors.New("symex: the program has fewer outputs")
	}
	s, err := newSession(inputs, limits)
	if err != nil {
		return nil, false, err
	}
	found, complete, err := s.explore(p, nil)
	if err != nil {
		return nil, false, err
	}
	for _, path := range found {
		if path.End != Halted {
			continue
		}
		condition := slices.Clip(path.condition)
		for i, w := range want {
			if w != nil {
				condition = append(condition, s.c.equal(path.outputs[i], constant(*w)))
			}
		}
		ok, err := s.possible(condition)
		if err != nil {
			return nil, false, err
		}
		if ok {
			e := s.example(path.secrets, path.outputs)
			return &e, complete, nil
		}
	}
	return nil, complete, nil
}

// ANCHOR_END: find

// Difference is a run on which two programs part.
type Difference struct {
	Inputs, Secrets []uint32
	First, Second   Path // what each does, with its example's outputs
}

// ANCHOR: compare

// Compare looks for inputs and secrets on which two programs do not end alike
// with the same outputs. It returns nil if there are none, which is certain
// only if the second result is true.
//
// Every path of the first program is followed, and under its condition every
// path of the second. Both take the same unknowns.
func Compare(p, q zkvm.Program, inputs []*uint32, limits Limits) (*Difference, bool, error) {
	if p.Outputs() != q.Outputs() {
		return nil, false, errors.New("symex: the programs have different numbers of outputs")
	}
	s, err := newSession(inputs, limits)
	if err != nil {
		return nil, false, err
	}
	first, complete, err := s.explore(p, nil)
	if err != nil {
		return nil, false, err
	}
	for _, a := range first {
		if a.End == TooLong {
			continue // already counted as not complete
		}
		second, all, err := s.explore(q, a.condition)
		if err != nil {
			return nil, false, err
		}
		complete = complete && all
		for _, b := range second {
			if b.End == TooLong {
				continue
			}
			condition := slices.Clip(b.condition)
			if a.End == b.End {
				differ := no
				for i := range a.outputs {
					differ = s.c.or(differ, -s.c.equal(a.outputs[i], b.outputs[i]))
				}
				condition = append(condition, differ)
			}
			ok, err := s.possible(condition)
			if err != nil {
				return nil, false, err
			}
			if ok {
				secrets := max(a.secrets, b.secrets)
				d := &Difference{First: a, Second: b}
				d.First.Example, d.Second.Example = s.example(secrets, a.outputs), s.example(secrets, b.outputs)
				d.Inputs, d.Secrets = d.First.Example.Inputs, d.First.Example.Secrets
				return d, complete, nil
			}
		}
	}
	return nil, complete, nil
}

// ANCHOR_END: compare
