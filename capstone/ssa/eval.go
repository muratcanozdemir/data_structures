package ssa

import (
	"errors"
	"fmt"
)

// Run evaluates a function directly, taking at most fuel blocks. It is the
// meaning that the passes and the generated code must keep.
func (f *Func) Run(inputs, secrets []uint32, fuel int) ([]uint32, error) {
	values := map[*Value]uint32{}
	memory := map[uint32]uint32{}
	var from *Block
	for b := f.Blocks[0]; ; fuel-- {
		if fuel <= 0 {
			return nil, errors.New("ssa: took too long")
		}
		// The phis of a block all take their values at once.
		phis := map[*Value]uint32{}
		for _, v := range b.Values {
			if v.Op == Phi {
				for i, p := range b.Preds {
					if p == from {
						phis[v] = values[v.Args[i]]
					}
				}
			}
		}
		for _, v := range b.Values {
			var x uint32
			switch v.Op {
			case Const:
				x = v.Imm
			case Input:
				if int(v.Imm) < len(inputs) {
					x = inputs[v.Imm]
				}
			case Secret:
				if len(secrets) == 0 {
					return nil, errors.New("ssa: the program wants more secrets")
				}
				x, secrets = secrets[0], secrets[1:]
			case Phi:
				x = phis[v]
			case Load, Store:
				address := values[v.Args[0]]
				if address >= 1<<16 {
					return nil, fmt.Errorf("ssa: no address %d", address)
				}
				if v.Op == Store {
					memory[address] = values[v.Args[1]]
					continue
				}
				x = memory[address]
			default:
				x = evaluate(v.Op, values[v.Args[0]], values[v.Args[1]])
			}
			values[v] = x
		}
		from = b
		switch b.Kind {
		case Jump:
			b = b.Succs[0]
		case Branch:
			if values[b.Control] != 0 {
				b = b.Succs[0]
			} else {
				b = b.Succs[1]
			}
		case Return:
			out := make([]uint32, len(b.Results))
			for i, r := range b.Results {
				out[i] = values[r]
			}
			return out, nil
		}
	}
}
