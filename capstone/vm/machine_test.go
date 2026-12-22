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

// Each instruction that takes values off the stack and puts one back.
func TestInstructions(t *testing.T) {
	num := func(a, b int, op Op) []Instr { return []Instr{{Const, a}, {Const, b}, {op, 0}, {Return, 0}} }
	for _, c := range []struct {
		name string
		code []Instr
		want int
	}{
		{"add", num(7, 2, Add), 9},
		{"sub", num(7, 2, Sub), 5},
		{"div", num(7, 2, Div), 3},
		{"eq", num(7, 7, Eq), 1},
		{"not eq", num(7, 2, Eq), 0},
		{"lt", num(2, 7, Lt), 1},
		{"not lt", num(7, 2, Lt), 0},
		{"first", append(num(7, 2, Pair)[:3], Instr{First, 0}, Instr{Return, 0}), 7},
		{"second", append(num(7, 2, Pair)[:3], Instr{Second, 0}, Instr{Return, 0}), 2},
		{"slide", []Instr{{Const, 1}, {Const, 2}, {Const, 3}, {Slide, 2}, {Return, 0}}, 3},
		{"jump", []Instr{{Jump, 2}, {Const, 1}, {Const, 2}, {Return, 0}}, 2},
		{"jump if zero", []Instr{{Const, 0}, {JumpFalse, 3}, {Const, 1}, {Const, 2}, {Return, 0}}, 2},
		{"match nothing", []Instr{{Nil, 0}, {Match, 3}, {Return, 0}, {Const, 4}, {Return, 0}}, 4},
		// The tail, then the head of a list of one, added.
		{"match a cell", []Instr{{Const, 5}, {Nil, 0}, {Cons, 0}, {Match, 0}, {Add, 0}, {Return, 0}}, 5},
	} {
		v, err := run(c.code, Limits{})
		if err != nil || v.O != nil || v.N != c.want {
			t.Errorf("%s: %v %v, want %d", c.name, v, err, c.want)
		}
	}
	if _, err := run(num(1, 0, Div), Limits{}); !errors.Is(err, ErrZero) {
		t.Error("divided by zero:", err)
	}
}
