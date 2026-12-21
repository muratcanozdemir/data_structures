package ssa

import (
	"fmt"
	"strings"
)

// ANCHOR: assemble

// assemble writes the chunks one after another, leaving out moves from a
// register to itself and jumps to the line that follows.
func (c *code) assemble(colour []int, results int) (string, int) {
	bodies := make([][]string, len(c.chunks))
	for i, ch := range c.chunks {
		for _, l := range ch.lines {
			r := func(v int) string { return fmt.Sprintf("r%d", colour[v]) }
			switch l.op {
			case mov:
				if colour[l.d] != colour[l.args[0]] {
					bodies[i] = append(bodies[i], fmt.Sprintf("mov %s, %s", r(l.d), r(l.args[0])))
				}
			case Const:
				bodies[i] = append(bodies[i], fmt.Sprintf("li %s, %d", r(l.d), l.imm))
			case Secret:
				bodies[i] = append(bodies[i], "secret "+r(l.d))
			case Store:
				bodies[i] = append(bodies[i], fmt.Sprintf("store %s, %s", r(l.args[0]), r(l.args[1])))
			case Load:
				bodies[i] = append(bodies[i], fmt.Sprintf("load %s, %s", r(l.d), r(l.args[0])))
			default:
				bodies[i] = append(bodies[i], fmt.Sprintf("%s %s, %s, %s", opNames[l.op], r(l.d), r(l.args[0]), r(l.args[1])))
			}
		}
	}
	// A chunk with nothing in it but a jump is passed through.
	target := func(i int) int {
		for seen := 0; len(bodies[i]) == 0 && c.chunks[i].kind == Jump && seen < len(c.chunks); seen++ {
			i = c.chunks[i].succs[0]
		}
		return i
	}
	var places []int // the chunks to write, in order
	for i := range c.chunks {
		if i == 0 || len(bodies[i]) > 0 || c.chunks[i].kind != Jump || target(i) == i {
			places = append(places, i)
		}
	}
	labelled := map[int]bool{}
	ends := make([][]string, len(places))
	for n, i := range places {
		ch, following := c.chunks[i], -1
		if n+1 < len(places) {
			following = places[n+1]
		}
		jump := func(format string, to int) {
			labelled[to] = true
			ends[n] = append(ends[n], fmt.Sprintf(format, to))
		}
		switch ch.kind {
		case Jump:
			if to := target(ch.succs[0]); to != following {
				jump("jmp L%d", to)
			}
		case Branch:
			yes, no, r := target(ch.succs[0]), target(ch.succs[1]), colour[ch.control]
			switch {
			case no == following:
				jump(fmt.Sprintf("jnz r%d, L%%d", r), yes)
			case yes == following:
				jump(fmt.Sprintf("jz r%d, L%%d", r), no)
			default:
				jump(fmt.Sprintf("jnz r%d, L%%d", r), yes)
				jump("jmp L%d", no)
			}
		case Return:
			if following >= 0 {
				ends[n] = append(ends[n], "halt")
			}
		}
	}
	var out strings.Builder
	fmt.Fprintf(&out, "outputs %d\n", results)
	count := 0
	for n, i := range places {
		if labelled[i] {
			fmt.Fprintf(&out, "L%d:\n", i)
		}
		for _, l := range append(bodies[i], ends[n]...) {
			fmt.Fprintf(&out, "\t%s\n", l)
			count++
		}
	}
	return out.String(), count
}

// ANCHOR_END: assemble
