// Package zkvm is a small computer whose runs can be proved: a STARK shows that
// a program, started with these inputs, halted with these outputs, to someone
// who does not run it and learns nothing of what it did in between.
package zkvm

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// ANCHOR: isa

const (
	// Registers hold 32 bits each.
	Registers = 8
	// Addresses of the memory, one register's worth at each, all zero at first.
	Addresses = 1 << 16
	// maxProgram bounds a program: the trace has a column for every instruction.
	maxProgram = 64
)

type opcode int

const (
	li     opcode = iota // li rd, n           rd = n
	mov                  // mov rd, ra         rd = ra
	add                  // add rd, ra, rb     rd = ra + rb, dropping the carry
	sub                  // sub rd, ra, rb     rd = ra - rb, wrapping round
	mul                  // mul rd, ra, rb     rd = the low half of ra * rb
	lt                   // lt rd, ra, rb      rd = 1 if ra < rb, else 0
	eq                   // eq rd, ra, rb      rd = 1 if ra = rb, else 0
	jmp                  // jmp label
	jz                   // jz ra, label       jump if ra is zero
	jnz                  // jnz ra, label      jump if it is not
	load                 // load rd, ra        rd = memory[ra]
	store                // store ra, rb       memory[ra] = rb
	secret               // secret rd          rd = the next number only the prover knows
	halt                 // halt
)

// ANCHOR_END: isa

// shapes says what each instruction is written with: d a register written, a
// and b registers read, n a number, l a label.
var shapes = [...]struct{ name, operands string }{
	li: {"li", "dn"}, mov: {"mov", "da"}, add: {"add", "dab"}, sub: {"sub", "dab"},
	mul: {"mul", "dab"}, lt: {"lt", "dab"}, eq: {"eq", "dab"}, jmp: {"jmp", "l"},
	jz: {"jz", "al"}, jnz: {"jnz", "al"}, load: {"load", "da"}, store: {"store", "ab"},
	secret: {"secret", "d"}, halt: {"halt", ""},
}

type instruction struct {
	op      opcode
	d, a, b int
	n       uint32
	target  int
}

func (i instruction) writes() bool { return strings.HasPrefix(shapes[i.op].operands, "d") }

// Program is assembled code. It always ends with a halt. What it outputs is
// the first registers, as many as it declares with "outputs n", or else one:
// whatever else they hold at the end stays with the prover.
type Program struct {
	code    []instruction
	outputs int
}

// Parse assembles a program. Each line is an instruction or a label ending in a
// colon; a semicolon starts a comment.
func Parse(source string) (Program, error) {
	type jump struct {
		at, line int
		label    string
	}
	p := Program{outputs: 1}
	var jumps []jump
	labels := map[string]int{}
	for number, line := range strings.Split(source, "\n") {
		line, _, _ = strings.Cut(line, ";")
		words := strings.Fields(strings.ReplaceAll(line, ",", " "))
		if len(words) == 0 {
			continue
		}
		fail := func(format string, args ...any) (Program, error) {
			return Program{}, fmt.Errorf("zkvm: line %d: "+format, append([]any{number + 1}, args...)...)
		}
		if label, ok := strings.CutSuffix(words[0], ":"); ok && len(words) == 1 {
			if _, twice := labels[label]; twice || label == "" {
				return fail("bad or repeated label %q", label)
			}
			labels[label] = len(p.code)
			continue
		}
		if words[0] == "outputs" && len(words) == 2 {
			n, err := strconv.Atoi(words[1])
			if err != nil || n < 0 || n > Registers {
				return fail("%q is not a number of registers", words[1])
			}
			p.outputs = n
			continue
		}
		var in instruction
		for in.op = 0; int(in.op) < len(shapes) && shapes[in.op].name != words[0]; in.op++ {
		}
		if int(in.op) == len(shapes) {
			return fail("no instruction %q", words[0])
		}
		operands := shapes[in.op].operands
		if len(words)-1 != len(operands) {
			return fail("%s takes %d operands", words[0], len(operands))
		}
		for k, kind := range operands {
			word := words[k+1]
			switch kind {
			case 'n':
				n, err := strconv.ParseUint(word, 0, 32)
				if err != nil {
					return fail("%q is not a 32-bit number", word)
				}
				in.n = uint32(n)
			case 'l':
				jumps = append(jumps, jump{len(p.code), number + 1, word})
			default:
				r, err := strconv.Atoi(strings.TrimPrefix(word, "r"))
				if err != nil || !strings.HasPrefix(word, "r") || r < 0 || r >= Registers {
					return fail("%q is not a register", word)
				}
				*map[rune]*int{'d': &in.d, 'a': &in.a, 'b': &in.b}[kind] = r
			}
		}
		p.code = append(p.code, in)
	}
	// Running off the end halts.
	p.code = append(p.code, instruction{op: halt})
	if len(p.code) > maxProgram {
		return Program{}, errors.New("zkvm: program too long")
	}
	for _, j := range jumps {
		target, ok := labels[j.label]
		if !ok {
			return Program{}, fmt.Errorf("zkvm: line %d: no label %q", j.line, j.label)
		}
		p.code[j.at].target = target
	}
	return p, nil
}
