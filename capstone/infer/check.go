package infer

import "errors"

// builtins are the functions every program starts with, and their types.
func builtins() *scope {
	v := func() *Type { return &Type{level: generic} }
	a, b := v(), v()
	c, d := v(), v()
	var s *scope
	for name, t := range map[string]*Type{
		"fst": arrow(pair(a, b), a),
		"snd": arrow(pair(c, d), d),
	} {
		s = s.with(name, t)
	}
	return s
}

// scope is the names in reach and their types, the newest first.
type scope struct {
	name string
	t    *Type
	up   *scope
}

func (s *scope) with(name string, t *Type) *scope { return &scope{name, t, s} }

func (s *scope) find(name string) *Type {
	for ; s != nil; s = s.up {
		if s.name == name {
			return s.t
		}
	}
	return nil
}

type checker struct {
	level int
	made  int // types copied so far
}

// maxTypes bounds the work of copying types. A few lines of pairs of pairs can
// give a type larger than any memory, since each use of a generic name copies
// its variables.
const maxTypes = 100_000

func (c *checker) fresh() *Type { return &Type{level: c.level} }

func (c *checker) same(at pos, got, want *Type, what string) error {
	if err := unify(got, want, map[[2]*Type]bool{}); err != nil {
		return at.errorf("%s: %v (%v, expected %v)", what, err, got, want)
	}
	return nil
}

// ANCHOR: infer

// infer finds the type of an expression.
func (c *checker) infer(env *scope, e expr) (*Type, error) {
	switch e := e.(type) {
	case *number:
		return intType, nil
	case *boolean:
		return boolType, nil
	case *empty:
		return list(c.fresh()), nil
	case *variable:
		t := env.find(e.name)
		if t == nil {
			return nil, e.errorf("%s is not defined", e.name)
		}
		copies := map[*Type]*Type{}
		t = instantiate(t, c.level, copies)
		if c.made += len(copies); c.made > maxTypes {
			return nil, e.errorf("the types are too large")
		}
		return t, nil
	case *function:
		// The parameter is some type, the same at every use in the body.
		param := c.fresh()
		body, err := c.infer(env.with(e.param, param), e.body)
		if err != nil {
			return nil, err
		}
		return arrow(param, body), nil
	case *apply:
		fun, err := c.infer(env, e.fun)
		if err != nil {
			return nil, err
		}
		arg, err := c.infer(env, e.arg)
		if err != nil {
			return nil, err
		}
		result := c.fresh()
		return result, c.same(e.pos, fun, arrow(arg, result), "cannot apply")
	case *let:
		t, err := c.define(env, e)
		if err != nil {
			return nil, err
		}
		return c.infer(env.with(e.name, t), e.body)
	default:
		return c.inferOther(env, e)
	}
}

// define finds the type of what a let names, and makes generic what it can.
func (c *checker) define(env *scope, d *let) (*Type, error) {
	c.level++
	defer func() { c.level-- }()
	var self *Type
	if d.rec {
		// Inside its own definition a function has one type.
		self = c.fresh()
		env = env.with(d.name, self)
	}
	t, err := c.infer(env, d.value)
	if err != nil {
		return nil, err
	}
	if d.rec {
		if err := c.same(d.pos, self, t, "the uses of "+d.name+" do not agree with its definition"); err != nil {
			return nil, err
		}
	}
	generalize(t, c.level-1, map[*Type]bool{})
	return t, nil
}

// ANCHOR_END: infer

func (c *checker) inferOther(env *scope, e expr) (*Type, error) {
	// expect infers e and requires it to be of type want.
	expect := func(env *scope, e expr, want *Type, what string) error {
		t, err := c.infer(env, e)
		if err != nil {
			return err
		}
		return c.same(e.at(), t, want, what)
	}
	switch e := e.(type) {
	case *cond:
		if err := expect(env, e.test, boolType, "the test of an if"); err != nil {
			return nil, err
		}
		t, err := c.infer(env, e.then)
		if err != nil {
			return nil, err
		}
		return t, expect(env, e.other, t, "the branches of an if")
	case *match:
		element := c.fresh()
		if err := expect(env, e.list, list(element), "what a match takes apart"); err != nil {
			return nil, err
		}
		t, err := c.infer(env, e.empty)
		if err != nil {
			return nil, err
		}
		return t, expect(env.with(e.head, element).with(e.tail, list(element)), e.notEmptyCase, t, "the cases of a match")
	case *binary:
		left, err := c.infer(env, e.left)
		if err != nil {
			return nil, err
		}
		right, err := c.infer(env, e.right)
		if err != nil {
			return nil, err
		}
		switch e.op {
		case ",":
			return pair(left, right), nil
		case "::":
			return right, c.same(e.pos, right, list(left), "the right of ::")
		}
		for _, t := range []*Type{left, right} {
			if err := c.same(e.pos, t, intType, "an operand of "+e.op); err != nil {
				return nil, err
			}
		}
		if e.op == "==" || e.op == "<" {
			return boolType, nil
		}
		return intType, nil
	}
	return nil, errors.New("infer: unknown expression")
}

// Binding is a name defined at the top level of a program, and its type.
type Binding struct {
	Name string
	Type *Type
}

// Program is a program that has been checked.
type Program struct {
	Bindings []Binding
	Type     *Type // of the last expression, or nil if there is none

	defs []*let
	last expr
}

// Check reads a program and finds the types of everything in it.
func Check(src string) (_ *Program, err error) {
	defer func() {
		result := "typed"
		if err != nil {
			result = "refused"
		}
		checks.Inc(result)
	}()
	defs, last, err := parse(src)
	if err != nil {
		return nil, err
	}
	p := &Program{defs: defs, last: last}
	c, env := &checker{}, builtins()
	for _, d := range defs {
		t, err := c.define(env, d)
		if err != nil {
			return nil, err
		}
		env = env.with(d.name, t)
		p.Bindings = append(p.Bindings, Binding{d.name, t})
	}
	if last != nil {
		if p.Type, err = c.infer(env, last); err != nil {
			return nil, err
		}
	}
	return p, nil
}
