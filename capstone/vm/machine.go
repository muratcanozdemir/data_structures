package vm

import (
	"errors"
	"fmt"
)

// Ways a run can fail. ErrBadCode is for code that no compiler of a typed
// language writes: a number called, a list added.
var (
	ErrZero    = errors.New("vm: division by zero")
	ErrSteps   = errors.New("vm: took too long")
	ErrDepth   = errors.New("vm: recursed too deeply")
	ErrBadCode = errors.New("vm: bad code")
)

// Value is a number, or an object: a pair, a list cell or a closure. The zero
// Value is the number 0, false and the empty list, which only the types tell
// apart.
type Value struct {
	N int
	O *Object
}

// Kind says what an object is.
type Kind uint8

const (
	PairKind Kind = iota + 1
	ConsKind
	ClosureKind
)

// Object is a value that does not fit in a word.
type Object struct {
	Kind   Kind
	Fn     int     // of a closure
	Fields []Value // the two of a pair or cell, or what a closure holds
}

type frame struct {
	fn      int
	at      int
	base    int // where slot 0 is in the stack
	closure *Object
}

// Limits bound a run. A zero field has its default.
type Limits struct {
	Steps int // instructions; 1<<30 if zero
	Stack int // values and frames; 1<<22 if zero
}

// Stats says what a run took.
type Stats struct {
	Steps   int
	Deepest int // most frames at once
	Objects int // allocated
}

// ANCHOR: run

// Run runs a program from its first function and returns what that returns.
func (p *Program) Run(limits Limits) (result Value, stats Stats, err error) {
	if limits.Steps <= 0 {
		limits.Steps = 1 << 30
	}
	if limits.Stack <= 0 {
		limits.Stack = 1 << 22
	}
	defer func() {
		// Code that reaches outside the stack or the program is bad code.
		if r := recover(); r != nil {
			err = fmt.Errorf("%w: %v", ErrBadCode, r)
		}
		outcome := "finished"
		if err != nil {
			outcome = "failed"
		}
		runs.Inc(outcome)
		instructions.Add(float64(stats.Steps))
	}()
	stack := []Value{{}} // the argument of the first function, which has none
	frames := []frame{{}}
	f := &frames[0]
	code := p.Funcs[0].Code
	push := func(v Value) { stack = append(stack, v) }
	pop := func() Value {
		v := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		return v
	}
	object := func(k Kind, fn, n int) Value {
		stats.Objects++
		o := &Object{Kind: k, Fn: fn, Fields: make([]Value, n)}
		copy(o.Fields, stack[len(stack)-n:])
		stack = stack[:len(stack)-n]
		return Value{O: o}
	}
	// want is the object of a kind.
	want := func(v Value, k Kind) *Object {
		if v.O == nil || v.O.Kind != k {
			panic("a value of the wrong kind")
		}
		return v.O
	}
	for {
		if stats.Steps++; stats.Steps > limits.Steps {
			return Value{}, stats, ErrSteps
		}
		in := code[f.at]
		f.at++
		switch in.Op {
		case Const:
			push(Value{N: in.A})
		case Nil:
			push(Value{})
		case Local:
			push(stack[f.base+in.A])
		case Free:
			push(f.closure.Fields[in.A])
		case Self:
			push(Value{O: f.closure})
		case Closure:
			push(object(ClosureKind, in.A, p.Funcs[in.A].Free))
		case Call, TailCall:
			arg := pop()
			callee := want(pop(), ClosureKind)
			if in.Op == TailCall {
				// The frame's values are finished with: the new ones take
				// their place.
				stack = stack[:f.base]
				f.fn, f.at, f.closure = callee.Fn, 0, callee
			} else {
				if len(frames)+len(stack) >= limits.Stack {
					return Value{}, stats, ErrDepth
				}
				frames = append(frames, frame{fn: callee.Fn, base: len(stack), closure: callee})
				f = &frames[len(frames)-1]
				stats.Deepest = max(stats.Deepest, len(frames))
			}
			push(arg)
			code = p.Funcs[f.fn].Code
		case Return:
			v := pop()
			if len(frames) == 1 {
				return v, stats, nil
			}
			stack = stack[:f.base]
			frames = frames[:len(frames)-1]
			f = &frames[len(frames)-1]
			code = p.Funcs[f.fn].Code
			push(v)
		// ANCHOR_END: run
		case Slide:
			v := pop()
			stack = stack[:len(stack)-in.A]
			push(v)
		case Jump:
			f.at = in.A
		case JumpFalse:
			if pop().N == 0 {
				f.at = in.A
			}
		case Match:
			v := pop()
			if v.O == nil {
				f.at = in.A
				continue
			}
			cell := want(v, ConsKind)
			push(cell.Fields[0])
			push(cell.Fields[1])
		case Pair:
			push(object(PairKind, 0, 2))
		case Cons:
			push(object(ConsKind, 0, 2))
		case First:
			push(want(pop(), PairKind).Fields[0])
		case Second:
			push(want(pop(), PairKind).Fields[1])
		case Add, Sub, Mul, Div, Eq, Lt:
			b, a := pop(), pop()
			if a.O != nil || b.O != nil {
				panic("arithmetic on an object")
			}
			var n int
			switch in.Op {
			case Add:
				n = a.N + b.N
			case Sub:
				n = a.N - b.N
			case Mul:
				n = a.N * b.N
			case Div:
				if b.N == 0 {
					return Value{}, stats, ErrZero
				}
				n = a.N / b.N
			case Eq:
				if a.N == b.N {
					n = 1
				}
			case Lt:
				if a.N < b.N {
					n = 1
				}
			}
			push(Value{N: n})
		default:
			panic("no such instruction")
		}
	}
}
