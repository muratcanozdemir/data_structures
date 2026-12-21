// Package sat decides whether a boolean formula can be made true. It is a
// conflict-driven clause-learning (CDCL) solver in the style of MiniSat: it
// guesses a value, follows what that forces, and when the guesses contradict
// each other it works out which of them were to blame, remembers that as a new
// clause, and jumps back past the guesses that did not matter.
//
// Formulas are in conjunctive normal form, in the DIMACS convention: a variable
// is a positive integer, its negation is the same integer made negative, and a
// clause is a list of such literals of which at least one must hold.
//
// A claim of "satisfiable" is checked by looking at the model. A claim of
// "unsatisfiable" is checked by a proof: the solver logs every clause it learns,
// and CheckProof replays the log with unit propagation alone, so the answer need
// not be taken on trust.
package sat

import (
	"errors"
	"slices"
	"sort"

	"github.com/muratcanozdemir/data_structures/capstone/heap"
)

// Result is what Solve found.
type Result int

const (
	// Unknown means the conflict limit ran out first.
	Unknown Result = iota
	// Sat means the formula, with the assumptions, has a model.
	Sat
	// Unsat means it has none.
	Unsat
)

func (r Result) String() string {
	switch r {
	case Sat:
		return "SATISFIABLE"
	case Unsat:
		return "UNSATISFIABLE"
	}
	return "UNKNOWN"
}

// lit is a literal as the solver holds it: twice the variable's index, plus one
// if it is negated. Flipping the lowest bit negates it.
type lit int32

func mkLit(dimacs int) lit {
	if dimacs < 0 {
		return lit(-dimacs-1)<<1 | 1
	}
	return lit(dimacs-1) << 1
}

func (l lit) v() int        { return int(l >> 1) }
func (l lit) neg() lit      { return l ^ 1 }
func (l lit) negated() bool { return l&1 == 1 }

func (l lit) dimacs() int {
	if l.negated() {
		return -(l.v() + 1)
	}
	return l.v() + 1
}

type clause struct {
	lits    []lit
	learnt  bool
	deleted bool
	act     float64
	lbd     int
}

// A watch says that a clause is watching a literal. The blocker is some other
// literal of the clause: if it is true the clause needs no visit.
type watch struct {
	c       *clause
	blocker lit
}

type heapItem struct {
	v   int32
	act float64
}

// Solver holds a formula and what it has learned from it. It is not safe for
// concurrent use.
type Solver struct {
	ok       bool // false once the clauses alone contradict each other
	original [][]int
	clauses  []*clause
	learnts  []*clause
	watches  [][]watch // by literal: clauses that watch it

	assign  []int8 // by variable: 0 unassigned, 1 true, -1 false
	level   []int32
	reason  []*clause
	phase   []bool // the value a variable last had, tried first next time
	trail   []lit
	lims    []int // where each decision level starts in the trail
	qhead   int   // trail[qhead:] has not been propagated
	seen    []bool
	toClear []lit

	activity []float64
	varInc   float64
	order    *heap.Heap[heapItem]
	claInc   float64

	// maxLearnts is how many learned clauses are kept before half are dropped.
	maxLearnts float64
	// restartBase is the number of conflicts in a Luby unit.
	restartBase int
	// ConflictLimit stops Solve after that many conflicts with Unknown. Zero
	// means no limit.
	ConflictLimit int

	proof   [][]int
	core    []int
	model   []bool
	stats   Stats
	assumps []lit
	// limitStart is the conflict count when the current Solve began.
	limitStart int
}

// Stats counts what a solver has done.
type Stats struct {
	Conflicts, Decisions, Propagations, Restarts, Learned, Deleted int
}

// New returns a solver with no clauses.
func New() *Solver {
	return &Solver{
		ok: true, varInc: 1, claInc: 1, restartBase: 100, maxLearnts: 2000,
		order: heap.New(func(a, b heapItem) bool { return a.act > b.act }),
	}
}

// Stats returns the counts so far.
func (s *Solver) Stats() Stats { return s.stats }

// NumVars is the number of variables the solver has seen.
func (s *Solver) NumVars() int { return len(s.assign) }

// NumClauses is the number of clauses added.
func (s *Solver) NumClauses() int { return len(s.original) }

// Clauses returns the clauses as they were added.
func (s *Solver) Clauses() [][]int { return s.original }

func (s *Solver) newVar() {
	v := len(s.assign)
	s.assign = append(s.assign, 0)
	s.level = append(s.level, 0)
	s.reason = append(s.reason, nil)
	s.phase = append(s.phase, false)
	s.seen = append(s.seen, false)
	s.activity = append(s.activity, 0)
	s.watches = append(s.watches, nil, nil)
	s.order.Push(heapItem{int32(v), 0})
}

func (s *Solver) value(l lit) int8 {
	a := s.assign[l.v()]
	if l.negated() {
		return -a
	}
	return a
}

func (s *Solver) decisionLevel() int { return len(s.lims) }

// AddClause adds a clause: at least one of the literals must hold. It reports
// false if the formula is now known to be unsatisfiable. A literal of zero is
// an error, since in DIMACS it ends the clause.
func (s *Solver) AddClause(lits ...int) bool {
	for _, d := range lits {
		if d == 0 {
			panic("sat: literal 0")
		}
		for max(d, -d) > len(s.assign) {
			s.newVar()
		}
	}
	s.original = append(s.original, slices.Clone(lits))
	if !s.ok {
		return false
	}
	s.cancelUntil(0)
	ls := make([]lit, 0, len(lits))
	for _, d := range lits {
		ls = append(ls, mkLit(d))
	}
	slices.Sort(ls)
	out := ls[:0]
	var prev lit = -1
	for _, l := range ls {
		switch {
		case s.value(l) == 1 || l == prev.neg() && prev >= 0:
			return true // already true, or holds either way
		case l == prev || s.value(l) == -1:
			// a repeat, or already false: leave it out
		default:
			out = append(out, l)
			prev = l
		}
	}
	switch len(out) {
	case 0:
		s.ok = false
	case 1:
		s.enqueue(out[0], nil)
		s.ok = s.propagate() == nil
	default:
		c := &clause{lits: slices.Clone(out)}
		s.clauses = append(s.clauses, c)
		s.attach(c)
	}
	if !s.ok {
		s.proof = append(s.proof, []int{})
	}
	return s.ok
}

func (s *Solver) attach(c *clause) {
	s.watches[c.lits[0]] = append(s.watches[c.lits[0]], watch{c, c.lits[1]})
	s.watches[c.lits[1]] = append(s.watches[c.lits[1]], watch{c, c.lits[0]})
}

func (s *Solver) enqueue(l lit, from *clause) {
	v := l.v()
	if l.negated() {
		s.assign[v] = -1
	} else {
		s.assign[v] = 1
	}
	s.level[v] = int32(s.decisionLevel())
	s.reason[v] = from
	s.trail = append(s.trail, l)
}

// ANCHOR: propagate
// propagate follows what the assignments so far force, using two watched
// literals per clause: a clause can only become unit or false when one of the
// two it watches turns false, so only those clauses are visited. It returns the
// clause that became false, if any.
func (s *Solver) propagate() *clause {
	var confl *clause
	for s.qhead < len(s.trail) && confl == nil {
		p := s.trail[s.qhead]
		s.qhead++
		s.stats.Propagations++
		fl := p.neg()
		ws := s.watches[fl]
		i, j := 0, 0
	next:
		for i < len(ws) {
			w := ws[i]
			i++
			if s.value(w.blocker) == 1 {
				ws[j] = w
				j++
				continue
			}
			c := w.c
			if c.deleted {
				continue // dropped here, now that someone has looked at it
			}
			if c.lits[0] == fl {
				c.lits[0], c.lits[1] = c.lits[1], fl
			}
			first := c.lits[0]
			nw := watch{c, first}
			if first != w.blocker && s.value(first) == 1 {
				ws[j] = nw
				j++
				continue
			}
			for k := 2; k < len(c.lits); k++ {
				if s.value(c.lits[k]) != -1 {
					c.lits[1], c.lits[k] = c.lits[k], fl
					s.watches[c.lits[1]] = append(s.watches[c.lits[1]], nw)
					continue next
				}
			}
			ws[j] = nw // no other literal to watch: unit or false
			j++
			if s.value(first) == -1 {
				confl = c
				s.qhead = len(s.trail)
				for i < len(ws) {
					ws[j] = ws[i]
					i++
					j++
				}
			} else {
				s.enqueue(first, c)
			}
		}
		s.watches[fl] = ws[:j]
	}
	return confl
}

// ANCHOR_END: propagate
func (s *Solver) cancelUntil(level int) {
	if s.decisionLevel() <= level {
		return
	}
	for c := len(s.trail) - 1; c >= s.lims[level]; c-- {
		l := s.trail[c]
		v := l.v()
		s.assign[v] = 0
		s.reason[v] = nil
		s.phase[v] = !l.negated()
		s.order.Push(heapItem{int32(v), s.activity[v]})
	}
	s.trail = s.trail[:s.lims[level]]
	s.lims = s.lims[:level]
	s.qhead = len(s.trail)
}

func (s *Solver) bumpVar(v int) {
	s.activity[v] += s.varInc
	if s.activity[v] > 1e100 {
		for i := range s.activity {
			s.activity[i] *= 1e-100
		}
		s.varInc *= 1e-100
		s.rebuildOrder()
	}
}

func (s *Solver) bumpClause(c *clause) {
	c.act += s.claInc
	if c.act > 1e20 {
		for _, l := range s.learnts {
			l.act *= 1e-20
		}
		s.claInc *= 1e-20
	}
}

// rebuildOrder drops the heap's stale entries: one is made each time a variable
// is unassigned, and bumping a variable makes the ones before it out of date.
func (s *Solver) rebuildOrder() {
	s.order = heap.New(func(a, b heapItem) bool { return a.act > b.act })
	for v, a := range s.assign {
		if a == 0 {
			s.order.Push(heapItem{int32(v), s.activity[v]})
		}
	}
}

func (s *Solver) abstractLevel(v int) uint32 { return 1 << (uint(s.level[v]) & 31) }

// ANCHOR: analyze
// analyze turns a conflict into a clause. Starting from the clause that failed,
// it resolves away, latest first, each literal of the current decision level
// that something implied, until one literal of that level is left: the first
// unique implication point. What remains says "these cannot all hold", and
// holds whatever the guesses were. It returns the clause, the level to return
// to, and the clause's literal block distance.
func (s *Solver) analyze(confl *clause) (learnt []lit, back int, lbd int) {
	learnt = []lit{0}
	pathC := 0
	p := lit(-1)
	idx := len(s.trail) - 1
	dl := int32(s.decisionLevel())
	for {
		if confl.learnt {
			s.bumpClause(confl)
		}
		for _, q := range confl.lits {
			if q == p {
				continue
			}
			v := q.v()
			if !s.seen[v] && s.level[v] > 0 {
				s.bumpVar(v)
				s.seen[v] = true
				if s.level[v] >= dl {
					pathC++
				} else {
					learnt = append(learnt, q)
				}
			}
		}
		for !s.seen[s.trail[idx].v()] {
			idx--
		}
		p = s.trail[idx]
		idx--
		confl = s.reason[p.v()]
		s.seen[p.v()] = false
		pathC--
		if pathC <= 0 {
			break
		}
	}
	learnt[0] = p.neg()

	// Minimize: a literal is redundant if the others imply it.
	s.toClear = append(s.toClear[:0], learnt...)
	var abstract uint32
	for _, l := range learnt[1:] {
		abstract |= s.abstractLevel(l.v())
	}
	out := learnt[:1]
	for _, l := range learnt[1:] {
		if s.reason[l.v()] == nil || !s.redundant(l, abstract) {
			out = append(out, l)
		}
	}
	for _, l := range s.toClear {
		s.seen[l.v()] = false
	}
	learnt = out

	back = 0
	if len(learnt) > 1 {
		best := 1
		for i := 2; i < len(learnt); i++ {
			if s.level[learnt[i].v()] > s.level[learnt[best].v()] {
				best = i
			}
		}
		learnt[1], learnt[best] = learnt[best], learnt[1]
		back = int(s.level[learnt[1].v()])
	}
	levels := map[int32]struct{}{}
	for _, l := range learnt {
		levels[s.level[l.v()]] = struct{}{}
	}
	return learnt, back, len(levels)
}

// ANCHOR_END: analyze
// redundant reports whether p, a literal of the learned clause, is implied by
// the other literals of it: every path back through the reasons ends at a
// literal that is already in the clause, or at level 0.
func (s *Solver) redundant(p lit, abstract uint32) bool {
	stack := []lit{p}
	top := len(s.toClear)
	for len(stack) > 0 {
		q := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		for _, l := range s.reason[q.v()].lits {
			v := l.v()
			if v == q.v() || s.seen[v] || s.level[v] == 0 {
				continue
			}
			if s.reason[v] != nil && s.abstractLevel(v)&abstract != 0 {
				s.seen[v] = true
				stack = append(stack, l)
				s.toClear = append(s.toClear, l)
				continue
			}
			for _, c := range s.toClear[top:] {
				s.seen[c.v()] = false
			}
			s.toClear = s.toClear[:top]
			return false
		}
	}
	return true
}

// analyzeFinal finds which assumptions made the assumption a impossible.
func (s *Solver) analyzeFinal(a lit) {
	s.core = []int{a.dimacs()}
	if s.decisionLevel() == 0 {
		return
	}
	s.seen[a.v()] = true
	for i := len(s.trail) - 1; i >= s.lims[0]; i-- {
		x := s.trail[i].v()
		if !s.seen[x] {
			continue
		}
		if s.reason[x] == nil {
			s.core = append(s.core, s.trail[i].dimacs()) // a decision here is an assumption
		} else {
			for _, l := range s.reason[x].lits[1:] {
				if s.level[l.v()] > 0 {
					s.seen[l.v()] = true
				}
			}
		}
		s.seen[x] = false
	}
	s.seen[a.v()] = false
}

func (s *Solver) pickBranch() lit {
	for {
		it, ok := s.order.Pop()
		if !ok {
			return -1
		}
		v := int(it.v)
		if s.assign[v] != 0 || it.act != s.activity[v] {
			continue
		}
		if s.phase[v] {
			return lit(v) << 1
		}
		return lit(v)<<1 | 1
	}
}

// reduceDB throws away the half of the learned clauses that have done least:
// those that are long, high in literal block distance and seldom used in a
// conflict. Clauses of two literals, of low block distance, or that are the
// reason for something now assigned are kept.
func (s *Solver) reduceDB() {
	locked := func(c *clause) bool {
		r := s.reason[c.lits[0].v()]
		return r == c && s.value(c.lits[0]) == 1
	}
	sort.Slice(s.learnts, func(i, j int) bool {
		a, b := s.learnts[i], s.learnts[j]
		if a.lbd != b.lbd {
			return a.lbd > b.lbd
		}
		return a.act < b.act
	})
	keep := s.learnts[:0]
	half := len(s.learnts) / 2
	for i, c := range s.learnts {
		if i < half && len(c.lits) > 2 && c.lbd > 2 && !locked(c) {
			c.deleted = true
			s.stats.Deleted++
		} else {
			keep = append(keep, c)
		}
	}
	s.learnts = keep
}

func (s *Solver) record(l []lit) {
	d := make([]int, len(l))
	for i, x := range l {
		d[i] = x.dimacs()
	}
	s.proof = append(s.proof, d)
}

// luby is the Luby sequence 1 1 2 1 1 2 4 ..., scaled by y^seq: restarts that
// are mostly short, and now and then long, whatever the formula.
func luby(y float64, x int) float64 {
	size, seq := 1, 0
	for size < x+1 {
		seq++
		size = 2*size + 1
	}
	for size-1 != x {
		size = (size - 1) >> 1
		seq--
		x %= size
	}
	r := 1.0
	for range seq {
		r *= y
	}
	return r
}

// ANCHOR: search
// search runs until it has a model, a refutation, or has had budget conflicts.
func (s *Solver) search(budget int) Result {
	conflicts := 0
	for {
		confl := s.propagate()
		if confl != nil {
			s.stats.Conflicts++
			conflicts++
			if s.decisionLevel() == 0 {
				s.ok = false
				s.proof = append(s.proof, []int{})
				return Unsat
			}
			learnt, back, lbd := s.analyze(confl)
			s.cancelUntil(back)
			s.record(learnt)
			s.stats.Learned++
			if len(learnt) == 1 {
				s.enqueue(learnt[0], nil)
			} else {
				c := &clause{lits: learnt, learnt: true, lbd: lbd}
				s.learnts = append(s.learnts, c)
				s.attach(c)
				s.bumpClause(c)
				s.enqueue(learnt[0], c)
			}
			s.varInc /= 0.95
			s.claInc /= 0.999
			continue
		}
		if budget >= 0 && conflicts >= budget {
			s.cancelUntil(0)
			return Unknown
		}
		if s.ConflictLimit > 0 && s.stats.Conflicts >= s.limitStart+s.ConflictLimit {
			s.cancelUntil(0)
			return Unknown
		}
		if float64(len(s.learnts)-len(s.trail)) >= s.maxLearnts {
			s.reduceDB()
		}
		next := lit(-1)
		for s.decisionLevel() < len(s.assumps) {
			a := s.assumps[s.decisionLevel()]
			switch s.value(a) {
			case 1:
				s.lims = append(s.lims, len(s.trail)) // already true: an empty level
				continue
			case -1:
				s.analyzeFinal(a)
				return Unsat
			}
			next = a
			break
		}
		if next < 0 {
			s.stats.Decisions++
			if next = s.pickBranch(); next < 0 {
				s.model = make([]bool, len(s.assign))
				for v, a := range s.assign {
					s.model[v] = a == 1
				}
				return Sat
			}
		}
		s.lims = append(s.lims, len(s.trail))
		s.enqueue(next, nil)
	}
}

// ANCHOR_END: search
// ErrNoModel is returned by Value when the last Solve did not find a model.
var ErrNoModel = errors.New("sat: no model")

// Solve looks for an assignment that satisfies every clause and makes every
// assumption true. Assumptions are literals that hold for this call only, so
// the same solver can be asked many questions, and what it learned in one helps
// with the next. If the answer is Unsat because of the assumptions, Core says
// which of them.
func (s *Solver) Solve(assumptions ...int) Result {
	s.model, s.core = nil, nil
	if !s.ok {
		return Unsat
	}
	s.assumps = s.assumps[:0]
	for _, d := range assumptions {
		for max(d, -d) > len(s.assign) {
			s.newVar()
		}
		s.assumps = append(s.assumps, mkLit(d))
	}
	s.limitStart = s.stats.Conflicts
	before := s.stats
	defer func() { publish(before, s.stats) }()
	s.cancelUntil(0)
	res := Unknown
	for restart := 0; res == Unknown; restart++ {
		if s.ConflictLimit > 0 && s.stats.Conflicts >= s.limitStart+s.ConflictLimit {
			break
		}
		if s.order.Len() > 8*len(s.assign)+1000 {
			s.rebuildOrder()
		}
		res = s.search(int(luby(2, restart) * float64(s.restartBase)))
		if res == Unknown {
			s.stats.Restarts++
			s.maxLearnts *= 1.02
		}
	}
	s.cancelUntil(0)
	solves.Inc(res.String())
	return res
}

// Value is the value of variable v in the model of the last Solve.
func (s *Solver) Value(v int) (bool, error) {
	if s.model == nil || v < 1 || v > len(s.model) {
		return false, ErrNoModel
	}
	return s.model[v-1], nil
}

// Model returns the last model as one literal per variable, true ones positive.
func (s *Solver) Model() []int {
	if s.model == nil {
		return nil
	}
	out := make([]int, len(s.model))
	for v, b := range s.model {
		out[v] = v + 1
		if !b {
			out[v] = -(v + 1)
		}
	}
	return out
}

// Core, after a Solve that returned Unsat, is a set of the assumptions that
// cannot hold together with the clauses. It is empty if the clauses alone have
// no model.
func (s *Solver) Core() []int { return s.core }

// Proof returns the clauses learned so far, in order, ending with the empty
// clause if the formula has been shown unsatisfiable. Each is implied by the
// formula and the ones before it, and by unit propagation alone.
func (s *Solver) Proof() [][]int { return s.proof }
