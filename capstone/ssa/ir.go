package ssa

import (
	"fmt"
	"slices"
	"strings"
)

// Op is what a value computes.
type Op uint8

const (
	Const  Op = iota + 1 // Imm
	Input                // the Imm'th input
	Secret               // the next secret
	Add
	Sub
	Mul
	Lt
	Eq
	Load  // memory[Args[0]]
	Store // memory[Args[0]] = Args[1]; it has no value
	Phi   // Args[i] if the block was entered from Preds[i]
)

var opNames = [...]string{Const: "const", Input: "input", Secret: "secret", Add: "add", Sub: "sub",
	Mul: "mul", Lt: "lt", Eq: "eq", Load: "load", Store: "store", Phi: "phi"}

// Value is one instruction, and what it computes.
type Value struct {
	ID    int
	Op    Op
	Imm   uint32
	Args  []*Value
	Block *Block

	replaced *Value // if a pass has found it equal to another
}

// real is the value that stands for v.
func (v *Value) real() *Value {
	for v.replaced != nil {
		v = v.replaced
	}
	return v
}

// Kind is how a block ends.
type Kind uint8

const (
	Jump   Kind = iota + 1 // to Succs[0]
	Branch                 // to Succs[0] if Control is not zero, else to Succs[1]
	Return                 // with Results
)

// Block is a run of instructions entered at the top and left at the bottom.
type Block struct {
	ID      int
	Values  []*Value
	Kind    Kind
	Control *Value
	Results []*Value
	Succs   []*Block
	Preds   []*Block

	sealed     bool // no more predecessors will come
	incomplete map[Var]*Value
}

// Func is a program.
type Func struct {
	Blocks []*Block // the first is the entry
	// Reserved is how much of memory the program uses, from address zero.
	// Spilled values are kept from the top down.
	Reserved int

	values, blocks int
}

func (f *Func) value(b *Block, op Op, imm uint32, args ...*Value) *Value {
	f.values++
	return &Value{ID: f.values, Op: op, Imm: imm, Args: args, Block: b}
}

func (f *Func) String() string {
	var s strings.Builder
	for _, b := range f.Blocks {
		fmt.Fprintf(&s, "b%d:", b.ID)
		for _, p := range b.Preds {
			fmt.Fprintf(&s, " <b%d", p.ID)
		}
		s.WriteByte('\n')
		for _, v := range b.Values {
			s.WriteString("  ")
			if v.Op != Store {
				fmt.Fprintf(&s, "v%d = ", v.ID)
			}
			s.WriteString(opNames[v.Op])
			if v.Op == Const || v.Op == Input {
				fmt.Fprintf(&s, " %d", v.Imm)
			}
			for _, a := range v.Args {
				fmt.Fprintf(&s, " v%d", a.ID)
			}
			s.WriteByte('\n')
		}
		switch b.Kind {
		case Jump:
			fmt.Fprintf(&s, "  jump b%d\n", b.Succs[0].ID)
		case Branch:
			fmt.Fprintf(&s, "  branch v%d b%d b%d\n", b.Control.ID, b.Succs[0].ID, b.Succs[1].ID)
		case Return:
			s.WriteString("  return")
			for _, r := range b.Results {
				fmt.Fprintf(&s, " v%d", r.ID)
			}
			s.WriteByte('\n')
		}
	}
	return s.String()
}

// Count is the number of instructions, phis among them.
func (f *Func) Count() (n int) {
	for _, b := range f.Blocks {
		n += len(b.Values)
	}
	return n
}

// Var is a variable of the source program, which may be assigned many times.
type Var int

// Builder makes a Func from a program with variables. A front end makes blocks,
// writes and reads variables in them, and seals each block once all the jumps
// into it have been made.
type Builder struct {
	f    *Func
	at   *Block
	defs map[Var]map[*Block]*Value
}

// NewBuilder returns a builder at the entry of an empty function.
func NewBuilder() *Builder {
	b := &Builder{f: &Func{}, defs: map[Var]map[*Block]*Value{}}
	entry := b.Block()
	b.Seal(entry)
	b.SetBlock(entry)
	return b
}

// Block makes a new block.
func (b *Builder) Block() *Block {
	b.f.blocks++
	blk := &Block{ID: b.f.blocks, incomplete: map[Var]*Value{}}
	b.f.Blocks = append(b.f.Blocks, blk)
	return blk
}

// SetBlock says where the next instructions go.
func (b *Builder) SetBlock(blk *Block) { b.at = blk }

// Reserve keeps memory for the program from address zero.
func (b *Builder) Reserve(n int) { b.f.Reserved = max(b.f.Reserved, n) }

func (b *Builder) emit(op Op, imm uint32, args ...*Value) *Value {
	v := b.f.value(b.at, op, imm, args...)
	b.at.Values = append(b.at.Values, v)
	return v
}

// Const, Input, Secret, Binary, Load and Store add an instruction.
func (b *Builder) Const(c uint32) *Value            { return b.emit(Const, c) }
func (b *Builder) Input(i int) *Value               { return b.emit(Input, uint32(i)) }
func (b *Builder) Secret() *Value                   { return b.emit(Secret, 0) }
func (b *Builder) Binary(op Op, x, y *Value) *Value { return b.emit(op, 0, x, y) }
func (b *Builder) Load(address *Value) *Value       { return b.emit(Load, 0, address) }
func (b *Builder) Store(address, value *Value)      { b.emit(Store, 0, address, value) }

func link(from *Block, to ...*Block) {
	from.Succs = to
	for _, t := range to {
		if t.sealed {
			panic("ssa: a jump into a sealed block")
		}
		t.Preds = append(t.Preds, from)
	}
}

// Jump, Branch and Return end the current block.
func (b *Builder) Jump(to *Block) {
	b.at.Kind = Jump
	link(b.at, to)
}

func (b *Builder) Branch(c *Value, then, other *Block) {
	b.at.Kind, b.at.Control = Branch, c
	link(b.at, then, other)
}

func (b *Builder) Return(results ...*Value) {
	b.at.Kind, b.at.Results = Return, results
}

// ANCHOR: braun

// Write gives a variable a value, from here on in this block.
func (b *Builder) Write(v Var, x *Value) { b.write(v, b.at, x) }

func (b *Builder) write(v Var, blk *Block, x *Value) {
	if b.defs[v] == nil {
		b.defs[v] = map[*Block]*Value{}
	}
	b.defs[v][blk] = x
}

// Read is the value a variable has here.
func (b *Builder) Read(v Var) *Value { return b.read(v, b.at) }

// read looks for the definition in this block, and failing that in those that
// lead to it. Where several do, the answer is a phi. In a block whose ways in
// are not all known yet, the head of a loop, the phi is left empty until the
// block is sealed.
func (b *Builder) read(v Var, blk *Block) *Value {
	if x, ok := b.defs[v][blk]; ok {
		return x
	}
	var x *Value
	switch {
	case !blk.sealed:
		x = b.phi(blk)
		blk.incomplete[v] = x
	case len(blk.Preds) == 1:
		x = b.read(v, blk.Preds[0])
	case len(blk.Preds) == 0:
		panic("ssa: a variable is read before it is written")
	default:
		x = b.phi(blk)
		b.write(v, blk, x) // first, so that a loop finds it and stops
		b.fill(v, x)
	}
	b.write(v, blk, x)
	return x
}

func (b *Builder) phi(blk *Block) *Value {
	x := b.f.value(blk, Phi, 0)
	blk.Values = slices.Insert(blk.Values, 0, x)
	return x
}

func (b *Builder) fill(v Var, phi *Value) {
	for _, p := range phi.Block.Preds {
		phi.Args = append(phi.Args, b.read(v, p))
	}
}

// Seal says that a block has all the ways into it that it will have.
func (b *Builder) Seal(blk *Block) {
	blk.sealed = true
	// In the order of the variables, so that the result is always the same.
	var vars []Var
	for v := range blk.incomplete {
		vars = append(vars, v)
	}
	slices.Sort(vars)
	for _, v := range vars {
		b.fill(v, blk.incomplete[v])
	}
	blk.incomplete = nil
}

// ANCHOR_END: braun

// Finish returns the function. Every block must have been ended and sealed.
func (b *Builder) Finish() (*Func, error) {
	for _, blk := range b.f.Blocks {
		if blk.Kind == 0 || !blk.sealed {
			return nil, fmt.Errorf("ssa: block b%d is not finished", blk.ID)
		}
	}
	return b.f, nil
}
