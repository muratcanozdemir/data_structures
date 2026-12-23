package zkc

import (
	"fmt"
	"slices"
	"strings"

	"context"
	"github.com/muratcanozdemir/data_structures/capstone/zkvm"
)

// Registers is how many the machine has; the program's variables and the
// temporaries of the expression being computed share them.
const registers = zkvm.Registers

type variable struct {
	reg  int  // of a scalar
	typ  kind // of a scalar
	size int  // of an array, else 0
	base int  // of an array: its first address
}

type compileError struct{ error }

type gen struct {
	lines  []string
	top    int // the first free register
	nvars  int // registers below this hold variables; the rest are temporaries
	scopes []map[string]*variable
	labels int
	memory int // the first free address
	limit  int // registers there are to use
}

// Compile turns source into zkvm assembly.
func Compile(source string) (string, error) {
	t, err := parseSource(source)
	if err != nil {
		return "", err
	}
	return generate(t, registers)
}

// Build compiles source and assembles it.
func Build(source string) (_ zkvm.Program, err error) {
	_, end := builds.Trace(context.Background())
	defer end(&err)
	asm, err := Compile(source)
	if err != nil {
		return zkvm.Program{}, err
	}
	p, err := zkvm.Parse(asm)
	if err != nil {
		return zkvm.Program{}, fmt.Errorf("zkc: the machine would not take the assembly (63 instructions at most): %w", err)
	}
	return p, nil
}

func generate(t tree, limit int) (asm string, err error) {
	defer func() {
		if r := recover(); r != nil {
			e, ok := r.(compileError)
			if !ok {
				panic(r)
			}
			err = e
		}
	}()
	g := &gen{scopes: []map[string]*variable{{}}, limit: limit}
	if len(t.inputs) > registers {
		return "", fmt.Errorf("zkc: at most %d inputs", registers)
	}
	for _, name := range t.inputs {
		if g.lookup(name) != nil {
			return "", fmt.Errorf("zkc: input %q twice", name)
		}
		g.scopes[0][name] = &variable{reg: g.top, typ: u32}
		g.top++
	}
	g.nvars = g.top
	last := len(t.body) - 1
	if last < 0 {
		return "", fmt.Errorf("zkc: the program has no output")
	}
	for i, s := range t.body {
		if _, ok := s.(output); ok != (i == last) {
			g.fail(s.at(), "output must be the last statement, and the only one at the top")
		}
	}
	for _, s := range t.body[:last] {
		g.statement(s)
	}
	g.output(t.body[last].(output))
	return strings.Join(g.lines, "\n") + "\n", nil
}

func (g *gen) fail(line int, format string, args ...any) {
	panic(compileError{fmt.Errorf("zkc: line %d: "+format, append([]any{line}, args...)...)})
}

func (g *gen) emit(format string, args ...any) {
	g.lines = append(g.lines, "\t"+fmt.Sprintf(format, args...))
}

func (g *gen) label(name string) { g.lines = append(g.lines, name+":") }

func (g *gen) newLabel() string {
	g.labels++
	return fmt.Sprintf("L%d", g.labels)
}

func (g *gen) lookup(name string) *variable {
	for _, scope := range slices.Backward(g.scopes) {
		if v := scope[name]; v != nil {
			return v
		}
	}
	return nil
}

func (g *gen) alloc(line int) int {
	if g.top >= g.limit {
		g.fail(line, "out of registers: too many variables and too deep an expression")
	}
	g.top++
	return g.top - 1
}

// --- types

func (g *gen) scalar(line int, name string) *variable {
	v := g.lookup(name)
	if v == nil {
		g.fail(line, "no variable %q", name)
	}
	return v
}

// typeOf checks an expression and says what it is.
func (g *gen) typeOf(e expr) kind {
	want := func(e expr, k kind) {
		if got := g.typeOf(e); got != k {
			g.fail(e.at(), "expected %s, found %s", k, got)
		}
	}
	switch e := e.(type) {
	case numLit, secretCall:
		return u32
	case boolLit:
		return boolean
	case ident:
		v := g.scalar(e.at(), e.name)
		if v.size > 0 {
			g.fail(e.at(), "%q is an array: index it", e.name)
		}
		return v.typ
	case index:
		v := g.scalar(e.at(), e.name)
		if v.size == 0 {
			g.fail(e.at(), "%q is not an array", e.name)
		}
		want(e.i, u32)
		if n, ok := e.i.(numLit); ok && int(n.v) >= v.size {
			g.fail(e.at(), "%q has %d elements, not %d", e.name, v.size, n.v+1)
		}
		return u32
	case not:
		want(e.x, boolean)
		return boolean
	case binary:
		switch e.op {
		case "+", "-", "*":
			want(e.l, u32)
			want(e.r, u32)
			return u32
		case "<", "<=", ">", ">=":
			want(e.l, u32)
			want(e.r, u32)
		case "&&", "||":
			want(e.l, boolean)
			want(e.r, boolean)
		default: // == and !=
			want(e.r, g.typeOf(e.l))
		}
		return boolean
	}
	panic("unreachable")
}

// --- expressions

// operand is a register holding e: a variable's own, or a temporary that the
// caller releases by putting g.top back.
func (g *gen) operand(e expr) int {
	if id, ok := e.(ident); ok {
		return g.lookup(id.name).reg
	}
	r := g.alloc(e.at())
	g.into(e, r)
	return r
}

// address is a register holding the address of an element.
// first is the register holding the left side of an operation that writes dst.
// If dst is a temporary nothing else reads, the side is computed right in it,
// so that a long chain of "and" does not need a register for every link.
func (g *gen) first(e expr, dst int) int {
	if _, ok := e.(ident); !ok && dst >= g.nvars {
		g.into(e, dst)
		return dst
	}
	return g.operand(e)
}

func (g *gen) address(e index) int {
	v := g.lookup(e.name)
	i := g.operand(e.i)
	if v.base == 0 {
		return i
	}
	a := g.alloc(e.at())
	g.emit("li r%d, %d", a, v.base)
	g.emit("add r%d, r%d, r%d", a, a, i)
	return a
}

// into computes e into register dst. Only the last instruction writes dst, so
// dst may be a variable that e reads.
func (g *gen) into(e expr, dst int) {
	save := g.top
	defer func() { g.top = save }()
	switch e := e.(type) {
	case numLit:
		g.emit("li r%d, %d", dst, e.v)
	case boolLit:
		g.emit("li r%d, %d", dst, map[bool]int{false: 0, true: 1}[e.v])
	case secretCall:
		g.emit("secret r%d", dst)
	case ident:
		if r := g.lookup(e.name).reg; r != dst {
			g.emit("mov r%d, r%d", dst, r)
		}
	case index:
		g.emit("load r%d, r%d", dst, g.address(e))
	case binary:
		if e.op == "+" || e.op == "-" || e.op == "*" {
			l := g.first(e.l, dst)
			r := g.operand(e.r)
			g.emit("%s r%d, r%d, r%d", map[string]string{"+": "add", "-": "sub", "*": "mul"}[e.op], dst, l, r)
			return
		}
		g.truth(e, dst)
	case not:
		g.truth(e, dst)
	}
}

// truth computes a bool into dst as 0 or 1.
func (g *gen) truth(e expr, dst int) {
	c, inverted := g.cond(e, dst, false)
	switch {
	case inverted:
		zero := g.alloc(e.at())
		g.emit("li r%d, 0", zero)
		g.emit("eq r%d, r%d, r%d", dst, c, zero)
	case c != dst:
		g.emit("mov r%d, r%d", dst, c)
	}
}

// cond computes a bool into a register that is true when it holds 1, or, if
// inverted is set, when it holds 0. A branch can use either without the
// instructions that would turn one into the other. If branch is set, a
// register that is true when it is not zero will do, so that "n != 0" costs
// nothing. If dst is not negative the
// result goes there, unless it is a variable that is already in a register.
func (g *gen) cond(e expr, dst int, branch bool) (reg int, inverted bool) {
	switch e := e.(type) {
	case not:
		reg, inverted = g.cond(e.x, dst, branch)
		return reg, !inverted
	case binary:
		save := g.top
		result := func() int {
			g.top = save // the operands are read before the result is written
			if dst >= 0 {
				return dst
			}
			return g.alloc(e.at())
		}
		switch e.op {
		case "&&", "||":
			l := g.first(e.l, dst)
			r := g.operand(e.r)
			out := result()
			if e.op == "&&" {
				g.emit("mul r%d, r%d, r%d", out, l, r)
				return out, false
			}
			g.emit("add r%d, r%d, r%d", out, l, r)
			after := g.top
			zero := g.alloc(e.at())
			g.emit("li r%d, 0", zero)
			g.emit("lt r%d, r%d, r%d", out, zero, out)
			g.top = after
			return out, false
		case "==", "!=":
			if zero, ok := e.r.(numLit); ok && zero.v == 0 && branch {
				return g.operand(e.l), e.op == "==" // zero is false already
			}
			l := g.first(e.l, dst)
			r := g.operand(e.r)
			out := result()
			g.emit("eq r%d, r%d, r%d", out, l, r)
			return out, e.op == "!="
		case "<", ">", "<=", ">=":
			l := g.first(e.l, dst)
			r := g.operand(e.r)
			if e.op == ">" || e.op == "<=" {
				l, r = r, l
			}
			out := result()
			g.emit("lt r%d, r%d, r%d", out, l, r)
			return out, e.op == "<=" || e.op == ">="
		}
	}
	// A bool that is not computed here: a variable, a constant, an element.
	if id, ok := e.(ident); ok {
		return g.lookup(id.name).reg, false
	}
	r := dst
	if r < 0 {
		r = g.alloc(e.at())
	}
	g.into(e, r)
	return r, false
}

// --- statements

func (g *gen) block(body []stmt) {
	save, vars := g.top, g.nvars
	g.scopes = append(g.scopes, map[string]*variable{})
	for _, s := range body {
		g.statement(s)
	}
	g.scopes = g.scopes[:len(g.scopes)-1]
	g.top, g.nvars = save, vars
}

// branchFalse jumps to label when the condition is false.
func (g *gen) branchFalse(e expr, label string) {
	if g.typeOf(e) != boolean {
		g.fail(e.at(), "a condition must be bool, not %s", g.typeOf(e))
	}
	save := g.top
	c, inverted := g.cond(e, -1, true)
	g.emit("%s r%d, %s", map[bool]string{false: "jz", true: "jnz"}[inverted], c, label)
	g.top = save
}

func (g *gen) statement(s stmt) {
	switch s := s.(type) {
	case let:
		if _, twice := g.scopes[len(g.scopes)-1][s.name]; twice {
			g.fail(s.at(), "%q is declared twice", s.name)
		}
		if s.size > 0 {
			if g.memory+s.size > zkvm.Addresses {
				g.fail(s.at(), "out of memory")
			}
			g.scopes[len(g.scopes)-1][s.name] = &variable{size: s.size, base: g.memory}
			g.memory += s.size
			return
		}
		k := g.typeOf(s.value)
		if s.typ != nil && *s.typ != k {
			g.fail(s.at(), "%q is %s, but this is %s", s.name, *s.typ, k)
		}
		r := g.alloc(s.at())
		g.into(s.value, r)
		g.scopes[len(g.scopes)-1][s.name] = &variable{reg: r, typ: k}
		g.nvars = g.top
	case assign:
		v := g.scalar(s.at(), s.name)
		if s.index == nil {
			if v.size > 0 {
				g.fail(s.at(), "%q is an array: index it", s.name)
			}
			if k := g.typeOf(s.value); k != v.typ {
				g.fail(s.at(), "%q is %s, but this is %s", s.name, v.typ, k)
			}
			g.into(s.value, v.reg)
			return
		}
		target := index{s.pos, s.name, s.index}
		g.typeOf(target)
		if g.typeOf(s.value) != u32 {
			g.fail(s.at(), "arrays hold u32")
		}
		save := g.top
		value := g.operand(s.value)
		g.emit("store r%d, r%d", g.address(target), value)
		g.top = save
	case ifStmt:
		end := g.newLabel()
		if s.els == nil {
			g.branchFalse(s.cond, end)
			g.block(s.then)
			g.label(end)
			return
		}
		other := g.newLabel()
		g.branchFalse(s.cond, other)
		g.block(s.then)
		g.emit("jmp %s", end)
		g.label(other)
		g.block(s.els)
		g.label(end)
	case while:
		top, end := g.newLabel(), g.newLabel()
		g.label(top)
		g.branchFalse(s.cond, end)
		g.block(s.body)
		g.emit("jmp %s", top)
		g.label(end)
	case output:
		// The one at the end of the top is not passed here, so this one is in a block.
		g.fail(s.at(), "output must be the last statement, and the only one at the top")
	}
}

// output leaves the values in the first registers. Each is computed into a
// register above every variable, and those then move down in order: a value
// is never in a register that an earlier move has written.
func (g *gen) output(s output) {
	if len(s.values) > registers {
		g.fail(s.at(), "at most %d outputs", registers)
	}
	for _, e := range s.values {
		g.typeOf(e) // a bool comes out as 0 or 1
	}
	g.lines = append([]string{fmt.Sprintf("outputs %d", len(s.values))}, g.lines...)
	temps := make([]int, len(s.values))
	for i, e := range s.values {
		temps[i] = -1
		if id, ok := e.(ident); ok && g.lookup(id.name).reg == i {
			continue // already in place
		}
		temps[i] = g.alloc(e.at())
		g.into(e, temps[i])
	}
	for i, t := range temps {
		if t >= 0 && t != i {
			g.emit("mov r%d, r%d", i, t)
		}
	}
}
