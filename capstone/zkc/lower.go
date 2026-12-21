package zkc

import (
	"math"

	"github.com/muratcanozdemir/data_structures/capstone/ssa"
)

// Lower turns source into a function in SSA form.
func Lower(source string) (*ssa.Func, error) {
	t, err := parseSource(source)
	if err != nil {
		return nil, err
	}
	// The direct compiler, given all the registers it could want, checks the
	// names and types. What it writes is thrown away.
	if _, err := generate(t, math.MaxInt); err != nil {
		return nil, err
	}
	l := &lowerer{b: ssa.NewBuilder(), scopes: []map[string]lowered{{}}}
	for i, name := range t.inputs {
		l.declare(name, l.b.Input(i))
	}
	for _, s := range t.body[:len(t.body)-1] {
		l.statement(s)
	}
	var results []*ssa.Value
	for _, e := range t.body[len(t.body)-1].(output).values {
		results = append(results, l.value(e))
	}
	l.b.Return(results...)
	return l.b.Finish()
}

// Optimized compiles source by way of SSA form: to the same effect as Compile,
// with fewer instructions, and with no limit on variables but memory.
func Optimized(source string) (string, ssa.Stats, error) {
	f, err := Lower(source)
	if err != nil {
		return "", ssa.Stats{}, err
	}
	ssa.Optimize(f)
	return ssa.Compile(f)
}

type lowered struct {
	v    ssa.Var // of a scalar
	size int     // of an array, else 0
	base int
}

type lowerer struct {
	b      *ssa.Builder
	scopes []map[string]lowered
	vars   ssa.Var
	memory int
}

func (l *lowerer) declare(name string, x *ssa.Value) {
	l.vars++
	l.scopes[len(l.scopes)-1][name] = lowered{v: l.vars}
	l.b.Write(l.vars, x)
}

func (l *lowerer) lookup(name string) lowered {
	for i := len(l.scopes) - 1; ; i-- {
		if v, ok := l.scopes[i][name]; ok {
			return v
		}
	}
}

func (l *lowerer) address(name string, i expr) *ssa.Value {
	v := l.lookup(name)
	at := l.value(i)
	if v.base == 0 {
		return at
	}
	return l.b.Binary(ssa.Add, l.b.Const(uint32(v.base)), at)
}

// value computes an expression, in the order the direct compiler does, since
// that is the order in which secrets are taken.
func (l *lowerer) value(e expr) *ssa.Value {
	b := l.b
	negate := func(x *ssa.Value) *ssa.Value { return b.Binary(ssa.Eq, x, b.Const(0)) }
	switch e := e.(type) {
	case numLit:
		return b.Const(e.v)
	case boolLit:
		return b.Const(map[bool]uint32{true: 1}[e.v])
	case secretCall:
		return b.Secret()
	case ident:
		return b.Read(l.lookup(e.name).v)
	case index:
		return b.Load(l.address(e.name, e.i))
	case not:
		return negate(l.value(e.x))
	case binary:
		x := l.value(e.l)
		y := l.value(e.r)
		switch e.op {
		case "+":
			return b.Binary(ssa.Add, x, y)
		case "-":
			return b.Binary(ssa.Sub, x, y)
		case "*", "&&":
			return b.Binary(ssa.Mul, x, y)
		case "||":
			return b.Binary(ssa.Lt, b.Const(0), b.Binary(ssa.Add, x, y))
		case "==":
			return b.Binary(ssa.Eq, x, y)
		case "!=":
			return negate(b.Binary(ssa.Eq, x, y))
		case "<":
			return b.Binary(ssa.Lt, x, y)
		case ">":
			return b.Binary(ssa.Lt, y, x)
		case "<=":
			return negate(b.Binary(ssa.Lt, y, x))
		case ">=":
			return negate(b.Binary(ssa.Lt, x, y))
		}
	}
	panic("zkc: unknown expression")
}

func (l *lowerer) block(body []stmt) {
	l.scopes = append(l.scopes, map[string]lowered{})
	for _, s := range body {
		l.statement(s)
	}
	l.scopes = l.scopes[:len(l.scopes)-1]
}

func (l *lowerer) statement(s stmt) {
	b := l.b
	switch s := s.(type) {
	case let:
		if s.size > 0 {
			l.scopes[len(l.scopes)-1][s.name] = lowered{size: s.size, base: l.memory}
			l.memory += s.size
			b.Reserve(l.memory)
			return
		}
		l.declare(s.name, l.value(s.value))
	case assign:
		if s.index == nil {
			b.Write(l.lookup(s.name).v, l.value(s.value))
			return
		}
		x := l.value(s.value)
		b.Store(l.address(s.name, s.index), x)
	case ifStmt:
		then, end := b.Block(), b.Block()
		other := end
		if s.els != nil {
			other = b.Block()
		}
		b.Branch(l.value(s.cond), then, other)
		b.Seal(then)
		b.SetBlock(then)
		l.block(s.then)
		b.Jump(end)
		if s.els != nil {
			b.Seal(other)
			b.SetBlock(other)
			l.block(s.els)
			b.Jump(end)
		}
		b.Seal(end)
		b.SetBlock(end)
	case while:
		head, body, end := b.Block(), b.Block(), b.Block()
		b.Jump(head)
		b.SetBlock(head)
		b.Branch(l.value(s.cond), body, end)
		b.Seal(body)
		b.SetBlock(body)
		l.block(s.body)
		b.Jump(head)
		b.Seal(head) // the way back is now known
		b.Seal(end)
		b.SetBlock(end)
	}
}
