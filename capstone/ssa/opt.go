package ssa

import (
	"slices"

	"github.com/muratcanozdemir/data_structures/capstone/zkvm"
)

// Optimize improves a function, in place, until no pass finds more to do.
func Optimize(f *Func) {
	for changed := true; changed; {
		changed = simplify(f)
		changed = branches(f) || changed
		changed = share(f) || changed
		changed = dead(f) || changed
	}
}

// resolve points every argument at the value that now stands for it, and drops
// those that have been replaced.
func resolve(f *Func) {
	for _, b := range f.Blocks {
		b.Values = slices.DeleteFunc(b.Values, func(v *Value) bool { return v.replaced != nil })
		for _, v := range b.Values {
			for i, a := range v.Args {
				v.Args[i] = a.real()
			}
		}
		if b.Control != nil {
			b.Control = b.Control.real()
		}
		for i, r := range b.Results {
			b.Results[i] = r.real()
		}
	}
}

func evaluate(op Op, x, y uint32) uint32 {
	switch op {
	case Add:
		return x + y
	case Sub:
		return x - y
	case Mul:
		return x * y
	case Lt:
		if x < y {
			return 1
		}
	case Eq:
		if x == y {
			return 1
		}
	}
	return 0
}

// ANCHOR: simplify

// simplify computes what can be computed now, and removes operations that do
// nothing: x+0, x*1, a phi whose arguments are all the same.
func simplify(f *Func) (changed bool) {
	for _, b := range f.Blocks {
		for _, v := range b.Values {
			if v.replaced != nil {
				continue
			}
			for i, a := range v.Args {
				v.Args[i] = a.real()
			}
			if v.Op == Phi {
				if same := onlyArgument(v); same != nil {
					v.replaced, changed = same, true
				}
				changed = changed || v.Op == Const
				continue
			}
			if v.Op < Add || v.Op > Eq {
				continue
			}
			x, y := v.Args[0], v.Args[1]
			constant := func(c uint32) {
				v.Op, v.Imm, v.Args, changed = Const, c, nil, true
			}
			is := func(a *Value, c uint32) bool { return a.Op == Const && a.Imm == c }
			replace := func(with *Value) { v.replaced, changed = with, true }
			switch {
			case x.Op == Const && y.Op == Const:
				constant(evaluate(v.Op, x.Imm, y.Imm))
			case (v.Op == Add || v.Op == Sub) && is(y, 0), v.Op == Mul && is(y, 1):
				replace(x)
			case v.Op == Add && is(x, 0), v.Op == Mul && is(x, 1):
				replace(y)
			case v.Op == Mul && (is(x, 0) || is(y, 0)), x == y && (v.Op == Sub || v.Op == Lt), v.Op == Lt && is(y, 0):
				constant(0)
			case x == y && v.Op == Eq:
				constant(1)
			}
		}
	}
	resolve(f)
	return changed
}

// onlyArgument is the one value a phi can have, or nil if it can have more.
// Its own value coming round a loop does not count.
func onlyArgument(phi *Value) *Value {
	var only *Value
	for _, a := range phi.Args {
		a = a.real()
		switch {
		case a == phi || a == only:
		case only != nil && !(a.Op == Const && only.Op == Const && a.Imm == only.Imm):
			return nil
		case only == nil:
			only = a
		}
	}
	// A constant from one of the ways in does not dominate the phi: it has to
	// be made again where the phi is.
	if only != nil && only.Op == Const && only.Block != phi.Block {
		phi.Op, phi.Imm, phi.Args = Const, only.Imm, nil
		return nil
	}
	return only
}

// ANCHOR_END: simplify

// branches turns a branch whose way is known into a jump, looks through tests
// for zero, and removes blocks that can no longer be reached.
func branches(f *Func) (changed bool) {
	for _, b := range f.Blocks {
		if b.Kind != Branch {
			continue
		}
		c := b.Control
		isZero := func(a *Value) bool { return a.Op == Const && a.Imm == 0 }
		switch {
		case c.Op == Const || b.Succs[0] == b.Succs[1]:
			keep, drop := b.Succs[0], b.Succs[1]
			if c.Op == Const && c.Imm == 0 {
				keep, drop = drop, keep
			}
			unlink(b, drop)
			b.Kind, b.Control, b.Succs, changed = Jump, nil, []*Block{keep}, true
		case c.Op == Eq && (isZero(c.Args[0]) || isZero(c.Args[1])):
			// "if x == 0" goes where "if x" does not.
			other := c.Args[0]
			if isZero(other) {
				other = c.Args[1]
			}
			b.Control, changed = other, true
			b.Succs[0], b.Succs[1] = b.Succs[1], b.Succs[0]
		}
	}
	reached := map[*Block]bool{}
	for _, b := range order(f) {
		reached[b] = true
	}
	for _, b := range f.Blocks {
		if !reached[b] {
			for _, s := range b.Succs {
				if reached[s] {
					unlink(b, s)
				}
			}
			changed = true
		}
	}
	f.Blocks = slices.DeleteFunc(f.Blocks, func(b *Block) bool { return !reached[b] })
	// A block that only leads to one that only comes from it is one block.
	for i := 0; i < len(f.Blocks); i++ {
		b := f.Blocks[i]
		for b.Kind == Jump && len(b.Succs[0].Preds) == 1 && b.Succs[0] != b && b.Succs[0] != f.Blocks[0] {
			next := b.Succs[0]
			for _, v := range next.Values {
				if v.Op == Phi {
					v.replaced = v.Args[0].real()
					continue
				}
				v.Block = b
				b.Values = append(b.Values, v)
			}
			b.Kind, b.Control, b.Results, b.Succs = next.Kind, next.Control, next.Results, next.Succs
			for _, s := range b.Succs {
				for j, p := range s.Preds {
					if p == next {
						s.Preds[j] = b
					}
				}
			}
			at := slices.Index(f.Blocks, next)
			f.Blocks = slices.Delete(f.Blocks, at, at+1)
			if at < i {
				i--
			}
			changed = true
		}
	}
	resolve(f)
	return changed
}

// unlink removes one edge, and the arguments of phis that came along it.
func unlink(from, to *Block) {
	i := slices.Index(to.Preds, from)
	to.Preds = slices.Delete(to.Preds, i, i+1)
	for _, v := range to.Values {
		if v.Op == Phi {
			v.Args = slices.Delete(v.Args, i, i+1)
		}
	}
}

// order lists the blocks that can be reached, each before those it leads to
// except round a loop (reverse postorder).
func order(f *Func) []*Block {
	var out []*Block
	seen := map[*Block]bool{}
	var visit func(*Block)
	visit = func(b *Block) {
		if seen[b] {
			return
		}
		seen[b] = true
		// The first successor last, so that it comes first after this block.
		for i := len(b.Succs) - 1; i >= 0; i-- {
			visit(b.Succs[i])
		}
		out = append(out, b)
	}
	visit(f.Blocks[0])
	slices.Reverse(out)
	return out
}

// ANCHOR: dominators

// dominators finds, for each block, the closest block that every path to it
// from the entry goes through (Cooper, Harvey and Kennedy, 2001).
func dominators(f *Func) (idom map[*Block]*Block, blocks []*Block) {
	blocks = order(f)
	number := map[*Block]int{}
	for i, b := range blocks {
		number[b] = i
	}
	idom = map[*Block]*Block{blocks[0]: blocks[0]}
	for changed := true; changed; {
		changed = false
		for _, b := range blocks[1:] {
			var d *Block
			for _, p := range b.Preds {
				if idom[p] == nil {
					continue
				}
				for q := p; d != q; {
					if d == nil {
						d = q
					} else if number[q] > number[d] {
						q = idom[q]
					} else {
						d = idom[d]
					}
				}
			}
			if idom[b] != d {
				idom[b], changed = d, true
			}
		}
	}
	return idom, blocks
}

// share replaces a computation by an earlier one of the same thing, where the
// earlier one is in a block that dominates it, so has always run.
func share(f *Func) (changed bool) {
	idom, blocks := dominators(f)
	// An argument is known by the value that computes it, or, if it is a
	// constant, by the number, however many times that was written.
	type arg struct {
		v *Value
		c uint32
	}
	type key struct {
		op   Op
		x, y arg
	}
	known := func(a *Value) arg {
		if a.Op == Const {
			return arg{c: a.Imm}
		}
		return arg{v: a}
	}
	before := func(a, b arg) bool {
		id := func(a arg) int {
			if a.v == nil {
				return 0
			}
			return a.v.ID
		}
		return id(a) < id(b) || id(a) == id(b) && a.c < b.c
	}
	seen := map[key][]*Value{}
	for _, b := range blocks {
		for _, v := range b.Values {
			for i, a := range v.Args {
				v.Args[i] = a.real()
			}
			// Loads may see another value after a store, and each secret is a
			// new one. A constant is as cheap to make again as to keep.
			if v.Op < Add || v.Op > Eq {
				continue
			}
			k := key{v.Op, known(v.Args[0]), known(v.Args[1])}
			if (v.Op == Add || v.Op == Mul || v.Op == Eq) && before(k.y, k.x) {
				k.x, k.y = k.y, k.x
			}
			for _, earlier := range seen[k] {
				for d := b; ; d = idom[d] {
					if d == earlier.Block {
						v.replaced, changed = earlier, true
					}
					if v.replaced != nil || d == idom[d] {
						break
					}
				}
				if v.replaced != nil {
					break
				}
			}
			if v.replaced == nil {
				seen[k] = append(seen[k], v)
			}
		}
	}
	resolve(f)
	return changed
}

// ANCHOR_END: dominators

// dead removes values that nothing uses. Stores have their effect, a secret
// that is not used must still be taken, or the next would be this one, and a
// load that may be outside the memory must still stop the run.
func dead(f *Func) (changed bool) {
	live := map[*Value]bool{}
	var mark func(*Value)
	mark = func(v *Value) {
		if !live[v] {
			live[v] = true
			for _, a := range v.Args {
				mark(a)
			}
		}
	}
	for _, b := range f.Blocks {
		if b.Control != nil {
			mark(b.Control)
		}
		for _, r := range b.Results {
			mark(r)
		}
		for _, v := range b.Values {
			inside := v.Op == Load && v.Args[0].Op == Const && v.Args[0].Imm < zkvm.Addresses
			if v.Op == Store || v.Op == Secret || v.Op == Load && !inside {
				mark(v)
			}
		}
	}
	for _, b := range f.Blocks {
		before := len(b.Values)
		b.Values = slices.DeleteFunc(b.Values, func(v *Value) bool { return !live[v] })
		changed = changed || len(b.Values) != before
	}
	return changed
}
