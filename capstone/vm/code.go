package vm

import (
	"fmt"
	"strings"
)

// Op is an instruction. A is its operand, where it has one.
type Op uint8

const (
	Const     Op = iota + 1 // push the integer A
	Nil                     // push the empty list
	Local                   // push slot A of the frame; slot 0 is the argument
	Free                    // push the A'th value the closure holds
	Self                    // push the closure that is running
	Closure                 // pop the values function A holds, push its closure
	Call                    // pop an argument and a closure, and enter it
	TailCall                // the same, in place of the current frame
	Return                  // leave the frame with the value on top
	Slide                   // remove A values from under the top
	Jump                    // to instruction A
	JumpFalse               // pop, and jump to A if it is zero
	Match                   // if the list on top is empty, pop it and jump to A; else push head and tail in its place
	Add
	Sub
	Mul
	Div
	Eq
	Lt
	Pair // pop two, push a pair
	Cons // pop two, push a list cell
	First
	Second
)

var names = [...]string{Const: "const", Nil: "nil", Local: "local", Free: "free", Self: "self", Closure: "closure",
	Call: "call", TailCall: "tailcall", Return: "return", Slide: "slide", Jump: "jump", JumpFalse: "jumpfalse",
	Match: "match", Add: "add", Sub: "sub", Mul: "mul", Div: "div", Eq: "eq", Lt: "lt", Pair: "pair", Cons: "cons",
	First: "first", Second: "second"}

// operand says which instructions have one.
var operand = map[Op]bool{Const: true, Local: true, Free: true, Closure: true, Slide: true, Jump: true, JumpFalse: true, Match: true}

// Instr is an instruction with its operand.
type Instr struct {
	Op Op
	A  int
}

// Func is the code of one function.
type Func struct {
	Name string
	Code []Instr
	Free int // values its closure holds
}

// Program is functions. The first is where it starts.
type Program struct{ Funcs []Func }

// String lists the code.
func (p *Program) String() string {
	var out strings.Builder
	for i, f := range p.Funcs {
		fmt.Fprintf(&out, "%d: %s, holds %d\n", i, f.Name, f.Free)
		for at, in := range f.Code {
			fmt.Fprintf(&out, "  %3d  %s", at, names[in.Op])
			if operand[in.Op] {
				fmt.Fprintf(&out, " %d", in.A)
			}
			out.WriteByte('\n')
		}
	}
	return out.String()
}
