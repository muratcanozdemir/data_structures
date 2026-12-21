package infer

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Ways a run can fail. ErrWrongType cannot happen to a program that passed
// Check: that is what the types are for.
var (
	ErrWrongType = errors.New("infer: a value of the wrong type")
	ErrZero      = errors.New("infer: division by zero")
	ErrSteps     = errors.New("infer: took too long")
)

// Value is what an expression comes to: an int, a bool, a *Cell, nil for the
// empty list, a Pair or a function.
type Value any

// Cell is a list that is not empty.
type Cell struct {
	Head Value
	Tail Value
}

// Pair is two values.
type Pair struct{ First, Second Value }

type closure struct {
	param string
	body  expr
	env   *frame
}

type builtin func(Value) (Value, error)

type frame struct {
	name  string
	value Value
	up    *frame
}

type machine struct{ steps, depth int }

// maxRecursion keeps a program that recurses without end from overflowing the
// stack of the machine that runs it.
const maxRecursion = 10000

func (m *machine) eval(env *frame, e expr) (Value, error) {
	m.steps--
	if m.depth++; m.steps < 0 || m.depth > maxRecursion {
		return nil, ErrSteps
	}
	defer func() { m.depth-- }()
	switch e := e.(type) {
	case *number:
		return e.value, nil
	case *boolean:
		return e.value, nil
	case *empty:
		return nil, nil
	case *variable:
		for ; env != nil; env = env.up {
			if env.name == e.name {
				return env.value, nil
			}
		}
		return nil, ErrWrongType
	case *function:
		return closure{e.param, e.body, env}, nil
	case *apply:
		fun, err := m.eval(env, e.fun)
		if err != nil {
			return nil, err
		}
		arg, err := m.eval(env, e.arg)
		if err != nil {
			return nil, err
		}
		switch f := fun.(type) {
		case closure:
			return m.eval(&frame{f.param, arg, f.env}, f.body)
		case builtin:
			return f(arg)
		}
		return nil, ErrWrongType
	case *let:
		inner, err := m.define(env, e)
		if err != nil {
			return nil, err
		}
		return m.eval(inner, e.body)
	case *cond:
		test, err := m.eval(env, e.test)
		if err != nil {
			return nil, err
		}
		b, ok := test.(bool)
		if !ok {
			return nil, ErrWrongType
		}
		if b {
			return m.eval(env, e.then)
		}
		return m.eval(env, e.other)
	case *match:
		v, err := m.eval(env, e.list)
		if err != nil {
			return nil, err
		}
		switch v := v.(type) {
		case nil:
			return m.eval(env, e.empty)
		case *Cell:
			return m.eval(&frame{e.tail, v.Tail, &frame{e.head, v.Head, env}}, e.notEmptyCase)
		}
		return nil, ErrWrongType
	case *binary:
		return m.binary(env, e)
	}
	return nil, ErrWrongType
}

func (m *machine) define(env *frame, d *let) (*frame, error) {
	inner := &frame{d.name, nil, env}
	scope := env
	if d.rec {
		scope = inner // the function can see itself
	}
	v, err := m.eval(scope, d.value)
	inner.value = v
	return inner, err
}

func (m *machine) binary(env *frame, e *binary) (Value, error) {
	left, err := m.eval(env, e.left)
	if err != nil {
		return nil, err
	}
	right, err := m.eval(env, e.right)
	if err != nil {
		return nil, err
	}
	switch e.op {
	case ",":
		return Pair{left, right}, nil
	case "::":
		return &Cell{left, right}, nil
	}
	a, aok := left.(int)
	b, bok := right.(int)
	if !aok || !bok {
		return nil, ErrWrongType
	}
	switch e.op {
	case "+":
		return a + b, nil
	case "-":
		return a - b, nil
	case "*":
		return a * b, nil
	case "/":
		if b == 0 {
			return nil, ErrZero
		}
		return a / b, nil
	case "==":
		return a == b, nil
	}
	return a < b, nil
}

func part(first bool) builtin {
	return func(v Value) (Value, error) {
		p, ok := v.(Pair)
		if !ok {
			return nil, ErrWrongType
		}
		if first {
			return p.First, nil
		}
		return p.Second, nil
	}
}

// Run evaluates a program's definitions and its last expression, in at most the
// given number of steps.
func (p *Program) Run(steps int) (Value, error) {
	m := &machine{steps: steps}
	env := &frame{"fst", part(true), &frame{"snd", part(false), nil}}
	for _, d := range p.defs {
		var err error
		if env, err = m.define(env, d); err != nil {
			return nil, err
		}
	}
	if p.last == nil {
		return nil, nil
	}
	return m.eval(env, p.last)
}

// maxShown bounds how much of a value Format writes out.
const maxShown = 100

// Format writes a value of type t.
func Format(v Value, t *Type) string {
	var out strings.Builder
	format(&out, v, find(t))
	return out.String()
}

func format(out *strings.Builder, v Value, t *Type) {
	if out.Len() > maxShown*4 {
		out.WriteString("...")
		return
	}
	switch v := v.(type) {
	case int:
		out.WriteString(strconv.Itoa(v))
	case bool:
		out.WriteString(strconv.FormatBool(v))
	case Pair:
		out.WriteByte('(')
		format(out, v.First, find(t.args[0]))
		out.WriteString(", ")
		format(out, v.Second, find(t.args[1]))
		out.WriteByte(')')
	case nil:
		out.WriteString("[]")
	case *Cell:
		out.WriteByte('[')
		for n, c := 0, v; c != nil; n++ {
			if n > 0 {
				out.WriteString(", ")
			}
			if n == maxShown {
				out.WriteString("...")
				break
			}
			format(out, c.Head, find(t.args[0]))
			c, _ = c.Tail.(*Cell)
		}
		out.WriteByte(']')
	default:
		fmt.Fprint(out, "<function>")
	}
}
