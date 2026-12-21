package vm

import (
	"errors"
	"strings"
	"testing"
)

func run(code []Instr, limits Limits) (Value, error) {
	v, _, err := (&Program{Funcs: []Func{{Code: code}}}).Run(limits)
	return v, err
}

func TestRun(t *testing.T) {
	v, err := run([]Instr{{Const, 6}, {Const, 7}, {Mul, 0}, {Return, 0}}, Limits{})
	if err != nil || v.N != 42 {
		t.Fatal(v, err)
	}
	// A function that calls itself for ever, plainly and in tail position.
	for op, want := range map[Op]error{Call: ErrDepth, TailCall: ErrSteps} {
		p := &Program{Funcs: []Func{
			{Code: []Instr{{Closure, 1}, {Const, 0}, {Call, 0}, {Return, 0}}},
			{Name: "f", Code: []Instr{{Self, 0}, {Local, 0}, {op, 0}, {Return, 0}}},
		}}
		if _, _, err := p.Run(Limits{Steps: 10000, Stack: 1000}); !errors.Is(err, want) {
			t.Errorf("%s: %v, want %v", names[op], err, want)
		}
		if s := p.String(); !strings.Contains(s, "closure 1") || !strings.Contains(s, names[op]+"\n") {
			t.Error(s)
		}
	}
}

// Code that no typed compiler writes fails with an error and does not crash.
func TestBadCode(t *testing.T) {
	for name, code := range map[string][]Instr{
		"calls a number":    {{Const, 1}, {Const, 1}, {Call, 0}},
		"adds a list":       {{Const, 1}, {Const, 1}, {Cons, 0}, {Const, 1}, {Add, 0}},
		"empty stack":       {{Add, 0}, {Add, 0}},
		"runs off the end":  {{Const, 1}},
		"no such op":        {{99, 0}},
		"no such function":  {{Closure, 5}},
		"first of a number": {{Const, 1}, {First, 0}},
		"matches a pair":    {{Const, 1}, {Const, 1}, {Pair, 0}, {Match, 0}},
	} {
		if _, err := run(code, Limits{}); !errors.Is(err, ErrBadCode) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
