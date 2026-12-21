package infer

import (
	"errors"
	"slices"

	"github.com/muratcanozdemir/data_structures/capstone/vm"
)

// ANCHOR: scope

// scoped is where the compiler knows each name to be while the code runs.
type scoped struct {
	locals map[string][]int // slots in the frame, the innermost last
	free   []string         // what the closure holds, in order
	self   string           // the function's own name, if it is recursive
	height int              // values in the frame so far
	code   []vm.Instr
}

func (s *scoped) emit(op vm.Op, a int) int {
	s.code = append(s.code, vm.Instr{Op: op, A: a})
	return len(s.code) - 1
}

// load pushes the value of a name.
func (s *scoped) load(name string) {
	switch slots := s.locals[name]; {
	case len(slots) > 0:
		s.emit(vm.Local, slots[len(slots)-1])
	case name == s.self:
		s.emit(vm.Self, 0)
	default:
		s.emit(vm.Free, slices.Index(s.free, name))
	}
	s.height++
}

// ANCHOR_END: scope

// bind names the value at a slot while body is compiled.
func (s *scoped) bind(name string, slot int, body func()) {
	s.locals[name] = append(s.locals[name], slot)
	body()
	s.locals[name] = s.locals[name][:len(s.locals[name])-1]
}

// used adds to out the names an expression takes from outside it.
func used(e expr, inside map[string]int, out *[]string) {
	under := func(e expr, names ...string) {
		for _, n := range names {
			inside[n]++
		}
		used(e, inside, out)
		for _, n := range names {
			inside[n]--
		}
	}
	switch e := e.(type) {
	case *variable:
		if inside[e.name] == 0 && !slices.Contains(*out, e.name) {
			*out = append(*out, e.name)
		}
	case *function:
		under(e.body, e.param)
	case *apply:
		under(e.fun)
		under(e.arg)
	case *let:
		if e.rec {
			under(e.value, e.name)
		} else {
			under(e.value)
		}
		under(e.body, e.name)
	case *cond:
		under(e.test)
		under(e.then)
		under(e.other)
	case *match:
		under(e.list)
		under(e.empty)
		under(e.notEmptyCase, e.head, e.tail)
	case *binary:
		under(e.left)
		under(e.right)
	}
}

type compiler struct{ p *vm.Program }

// ANCHOR: function

// closure compiles a function and the instructions that make its closure: the
// values it takes from around it are pushed, and Closure collects them.
func (c *compiler) closure(s *scoped, f *function, self string) {
	var free []string
	inside := map[string]int{f.param: 1}
	if self != "" && self != f.param {
		inside[self] = 1
	}
	used(f.body, inside, &free)
	index := len(c.p.Funcs)
	c.p.Funcs = append(c.p.Funcs, vm.Func{Name: self, Free: len(free)})
	inner := &scoped{locals: map[string][]int{f.param: {0}}, free: free, height: 1}
	if self != f.param {
		inner.self = self
	}
	c.expression(inner, f.body, true)
	inner.emit(vm.Return, 0)
	c.p.Funcs[index].Code = inner.code
	for _, name := range free {
		s.load(name)
	}
	s.emit(vm.Closure, index)
	s.height += 1 - len(free)
}

// ANCHOR_END: function

// let compiles what a let names, leaving it on the stack.
func (c *compiler) define(s *scoped, d *let) {
	if d.rec {
		c.closure(s, d.value.(*function), d.name)
		return
	}
	c.expression(s, d.value, false)
}

var operators = map[string]vm.Op{"+": vm.Add, "-": vm.Sub, "*": vm.Mul, "/": vm.Div, "==": vm.Eq, "<": vm.Lt,
	",": vm.Pair, "::": vm.Cons}

// ANCHOR: expression

// expression compiles e to instructions that leave its value on top of the
// stack. In tail position nothing remains to be done with the value but to
// return it, so a call can give up its frame.
func (c *compiler) expression(s *scoped, e expr, tail bool) {
	switch e := e.(type) {
	case *number:
		s.emit(vm.Const, e.value)
		s.height++
	case *boolean:
		s.emit(vm.Const, map[bool]int{true: 1}[e.value])
		s.height++
	case *empty:
		s.emit(vm.Nil, 0)
		s.height++
	case *variable:
		s.load(e.name)
	case *function:
		c.closure(s, e, "")
	case *apply:
		c.expression(s, e.fun, false)
		c.expression(s, e.arg, false)
		if tail {
			s.emit(vm.TailCall, 0)
		} else {
			s.emit(vm.Call, 0)
		}
		s.height--
	case *let:
		c.define(s, e)
		s.bind(e.name, s.height-1, func() { c.expression(s, e.body, tail) })
		s.emit(vm.Slide, 1)
		s.height--
	case *cond:
		c.expression(s, e.test, false)
		otherwise := s.emit(vm.JumpFalse, 0)
		s.height--
		c.expression(s, e.then, tail)
		end := s.emit(vm.Jump, 0)
		s.code[otherwise].A = len(s.code)
		s.height--
		c.expression(s, e.other, tail)
		s.code[end].A = len(s.code)
	case *match:
		c.expression(s, e.list, false)
		none := s.emit(vm.Match, 0)
		head := s.height - 1
		s.height++ // the list is replaced by its head and tail
		s.bind(e.head, head, func() {
			s.bind(e.tail, head+1, func() { c.expression(s, e.notEmptyCase, tail) })
		})
		s.emit(vm.Slide, 2)
		s.height -= 2
		end := s.emit(vm.Jump, 0)
		s.code[none].A = len(s.code)
		s.height = head
		c.expression(s, e.empty, tail)
		s.code[end].A = len(s.code)
	case *binary:
		c.expression(s, e.left, false)
		c.expression(s, e.right, false)
		s.emit(operators[e.op], 0)
		s.height--
	}
}

// ANCHOR_END: expression

// Compile turns a checked program into bytecode.
func (p *Program) Compile() *vm.Program {
	c := &compiler{p: &vm.Program{Funcs: []vm.Func{{Name: "main"}}}}
	s := &scoped{locals: map[string][]int{}, height: 1} // slot 0 is main's argument
	// The builtins are functions like any other.
	for _, b := range []struct {
		name string
		op   vm.Op
	}{{"fst", vm.First}, {"snd", vm.Second}} {
		c.p.Funcs = append(c.p.Funcs, vm.Func{Name: b.name, Code: []vm.Instr{{Op: vm.Local}, {Op: b.op}, {Op: vm.Return}}})
		s.emit(vm.Closure, len(c.p.Funcs)-1)
		s.locals[b.name] = []int{s.height}
		s.height++
	}
	for _, d := range p.defs {
		c.define(s, d)
		s.locals[d.name] = append(s.locals[d.name], s.height-1)
	}
	if p.last != nil {
		c.expression(s, p.last, false)
	} else {
		s.emit(vm.Nil, 0)
	}
	s.emit(vm.Return, 0)
	c.p.Funcs[0].Code = s.code
	return c.p
}

// RunVM compiles a program and runs the bytecode: to the same effect as Run.
func (p *Program) RunVM(steps int) (Value, vm.Stats, error) {
	v, stats, err := p.Compile().Run(vm.Limits{Steps: steps})
	switch {
	case errors.Is(err, vm.ErrZero):
		return nil, stats, ErrZero
	case errors.Is(err, vm.ErrSteps), errors.Is(err, vm.ErrDepth):
		return nil, stats, ErrSteps
	case errors.Is(err, vm.ErrBadCode):
		return nil, stats, ErrWrongType
	case err != nil:
		return nil, stats, err
	case p.last == nil:
		return nil, stats, nil
	}
	return convert(v, p.Type), stats, nil
}

// convert makes of a machine's value the one that Run would give, which needs
// the type: to the machine, 0, false and the empty list are one.
func convert(v vm.Value, t *Type) Value {
	t = find(t)
	switch t.name {
	case "int":
		return v.N
	case "bool":
		return v.N != 0
	case "pair":
		return Pair{convert(v.O.Fields[0], t.args[0]), convert(v.O.Fields[1], t.args[1])}
	case "list":
		var first, last *Cell
		for o := v.O; o != nil; o = o.Fields[1].O {
			c := &Cell{Head: convert(o.Fields[0], t.args[0])}
			if last == nil {
				first = c
			} else {
				last.Tail = c
			}
			last = c
		}
		if first == nil {
			return nil
		}
		return first
	case "func":
		return builtin(nil)
	}
	// A type not known: whatever the value looks like.
	switch {
	case v.O == nil:
		return nil
	case v.O.Kind == vm.ClosureKind:
		return builtin(nil)
	}
	return v.N
}
