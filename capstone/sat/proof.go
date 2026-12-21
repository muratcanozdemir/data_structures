package sat

import (
	"fmt"
	"slices"
)

// CheckProof replays a proof against a formula. Each clause of the proof must
// follow from the formula and the clauses before it by reverse unit
// propagation: assume every literal of the clause false, and unit propagation
// alone must reach a contradiction. The last clause must be empty. The check
// shares no code with the solver, so a bug in the solver's analysis shows up as
// a step that does not follow.
func CheckProof(formula, proof [][]int) error {
	c := &checker{}
	for _, cl := range formula {
		c.add(cl)
	}
	if len(proof) == 0 || len(proof[len(proof)-1]) != 0 {
		return fmt.Errorf("sat: proof does not end with the empty clause")
	}
	for i, cl := range proof {
		if !c.rup(cl) {
			return fmt.Errorf("sat: step %d of the proof, %v, does not follow by unit propagation", i+1, cl)
		}
		c.add(cl)
	}
	return nil
}

type checker struct {
	clauses [][]int
	units   []int // the clauses of one literal, which no watching reaches
	empty   bool  // a clause with no literal has been added
	occ     [][]int32
	val     []bool // by index of a literal: it is true
	set     []int  // the literals made true by the check under way
}

// idx numbers literals 0, 1, 2, ...: variable v is 2v-2 and its negation 2v-1.
func idx(l int) int {
	if l > 0 {
		return 2*l - 2
	}
	return -2*l - 1
}

func (c *checker) grow(l int) {
	for n := idx(l) | 1; len(c.val) <= n; {
		c.val = append(c.val, false, false)
		c.occ = append(c.occ, nil, nil)
	}
}

func (c *checker) add(cl []int) {
	cl = slices.Compact(slices.Sorted(slices.Values(cl))) // a repeated literal would count twice
	for _, l := range cl {
		c.grow(l)
		c.occ[idx(l)] = append(c.occ[idx(l)], int32(len(c.clauses)))
	}
	switch len(cl) {
	case 0:
		c.empty = true
	case 1:
		c.units = append(c.units, cl[0])
	}
	c.clauses = append(c.clauses, cl)
}

// rup reports whether assuming the clause false leads to a conflict.
func (c *checker) rup(cl []int) bool {
	c.set = c.set[:0]
	defer func() {
		for _, l := range c.set {
			c.val[idx(l)] = false
		}
	}()
	// assume sets l true, and reports false if it is already false.
	assume := func(l int) bool {
		c.grow(l)
		if c.val[idx(-l)] {
			return false
		}
		if !c.val[idx(l)] {
			c.val[idx(l)] = true
			c.set = append(c.set, l)
		}
		return true
	}
	if c.empty {
		return true
	}
	for _, l := range cl {
		if !assume(-l) {
			return true // the clause has both a literal and its negation
		}
	}
	for _, u := range c.units {
		if !assume(u) {
			return true
		}
	}
	for head := 0; head < len(c.set); head++ {
		l := c.set[head]
		for _, i := range c.occ[idx(-l)] { // clauses that lost a literal
			unassigned, last, sat := 0, 0, false
			for _, m := range c.clauses[i] {
				switch {
				case c.val[idx(m)]:
					sat = true
				case !c.val[idx(-m)]:
					unassigned++
					last = m
				}
				if sat {
					break
				}
			}
			if sat {
				continue
			}
			if unassigned == 0 {
				return true
			}
			if unassigned == 1 && !assume(last) {
				return true
			}
		}
	}
	return false
}
