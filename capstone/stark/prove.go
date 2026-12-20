package stark

import (
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"

	"context"
	"github.com/muratcanozdemir/data_structures/capstone/mlog"
	"github.com/muratcanozdemir/data_structures/capstone/transcript"
)

// Prove proves that the trace, given as rows, satisfies the AIR.
func Prove(air AIR, trace [][]Elem) (_ *Proof, err error) {
	_, end := proofs.Trace(context.Background())
	defer end(&err)
	if err := Check(air, trace); err != nil {
		return nil, err
	}
	return prove(air, trace)
}

// Check says what is wrong with a trace, if anything. It runs every step, which
// is what the verifier of a proof is spared.
func Check(air AIR, trace [][]Elem) error {
	if _, err := sizesFor(air, len(trace)); err != nil {
		return err
	}
	for i, row := range trace {
		if len(row) != air.Width {
			return fmt.Errorf("stark: row %d has %d columns, not %d", i, len(row), air.Width)
		}
		for _, v := range row {
			if v >= P {
				return fmt.Errorf("stark: row %d is not reduced", i)
			}
		}
	}
	var extra [][]Elem
	var random []Ext
	if x := air.Extra; x != nil {
		for range x.Challenges {
			r := randomElems(2)
			random = append(random, Ext{r[0], r[1]})
		}
		extra = x.Columns(trace, random)
		if len(extra) != len(trace) {
			return errors.New("stark: wrong number of extra rows")
		}
		for i := range extra {
			if len(extra[i]) != x.Width || !reduced(extra[i]...) {
				return fmt.Errorf("stark: extra row %d is bad", i)
			}
		}
		for i := range len(trace) - 1 {
			for j, v := range x.Transition(trace[i], trace[i+1], extra[i], extra[i+1], publicRow(air, i), random) {
				if v != (Ext{}) {
					return fmt.Errorf("stark: extra constraint %d fails after row %d", j, i)
				}
			}
		}
	}
	for i := range len(trace) - 1 {
		for j, v := range air.Transition(trace[i], trace[i+1], publicRow(air, i)) {
			if v != 0 {
				return fmt.Errorf("stark: constraint %d fails after row %d", j, i)
			}
		}
	}
	for _, b := range air.Boundary {
		row, column := trace[b.Row], b.Column
		if column >= air.Width {
			row, column = extra[b.Row], column-air.Width
		}
		if row[column] != b.Value {
			return errors.New("stark: a boundary value is wrong")
		}
	}
	return nil
}

// publicRow is the public columns' values on one row.
func publicRow(air AIR, i int) []Elem {
	row := make([]Elem, len(air.Public))
	for j, column := range air.Public {
		row[j] = column[i]
	}
	return row
}

// prove does not check the trace, so that tests can try to cheat.
func prove(air AIR, trace [][]Elem) (*Proof, error) {
	s, err := sizesFor(air, len(trace))
	if err != nil {
		return nil, err
	}
	return proveColumns(air, s, trace, extendTrace(s, air.Width, trace)), nil
}

// ANCHOR: extend

// extendTrace turns each column of the trace into the polynomial through its
// values, plus a random multiple of x^length - 1. That is zero on the trace's
// points, so the rows are unchanged, and random everywhere else.
func extendTrace(s sizes, width int, trace [][]Elem) [][]Elem {
	columns := make([][]Elem, width)
	for c := range columns {
		values := make([]Elem, s.length)
		for i, row := range trace {
			values[i] = row[c]
		}
		coefficients := append(interpolate(values), make([]Elem, s.trace-s.length)...)
		for i, r := range randomElems(hiding) {
			coefficients[i] = coefficients[i].Sub(r)
			coefficients[s.length+i] = coefficients[s.length+i].Add(r)
		}
		// The coset is shifted so that it misses the trace's points, where the
		// divisors are zero and the columns show the trace.
		columns[c] = extend(coefficients, s.domain, generator)
	}
	return columns
}

// randomMask is a random polynomial with coefficients in the large field: two
// columns, for its two parts.
func randomMask(s sizes) [][]Elem {
	return [][]Elem{
		extend(randomElems(s.composition), s.domain, generator),
		extend(randomElems(s.composition), s.domain, generator),
	}
}

// ANCHOR_END: extend

// proveColumns commits to the extended columns and runs the rest of the proof.
func proveColumns(air AIR, s sizes, trace, columns [][]Elem) *Proof {
	p := newProver(air, s, trace, columns)
	p.commit(evaluate(p.composition, s, p.trace, p.extra, p.mask))
	return p.open(p.grind())
}

// prover is the state between the steps of a proof.
type prover struct {
	s           sizes
	t           *transcript.Transcript
	trace, mask *table
	extra       *table // nil if the AIR has no second round
	composition *composition
	layers      [][]Ext
	trees       []*mlog.Tree
	seed        []byte // of the proof of work
	proof       Proof
}

// newProver commits to the trace and the mask, then to the extra columns if
// there are any, and only then learns the weights. columns are the trace's,
// extended.
func newProver(air AIR, s sizes, trace, columns [][]Elem) *prover {
	p := &prover{s: s, t: begin(air, s.length)}
	p.trace, p.mask = commitColumns(s, columns), commitColumns(s, randomMask(s))
	p.proof.Trace, p.proof.Mask = p.trace.root, p.mask.root
	p.t.Append("trace", p.trace.root[:])
	p.t.Append("mask", p.mask.root[:])
	random := challenges(p.t, air)
	if x := air.Extra; x != nil {
		p.extra = commitColumns(s, extendTrace(s, x.Width, x.Columns(trace, random)))
		p.proof.Extra = p.extra.root
		p.t.Append("extra", p.extra.root[:])
	}
	p.composition = newComposition(p.t, air, s, random)
	return p
}

// table is committed columns, ready to be opened row by row.
type table struct {
	columns [][]Elem
	salts   []byte
	tree    mlog.Tree
	root    mlog.Hash
}

func commitColumns(s sizes, columns [][]Elem) *table {
	c := &table{columns: columns, salts: make([]byte, saltSize*s.domain)}
	rand.Read(c.salts)
	for i := range s.domain {
		c.tree.Append(leaf(c.salt(i), c.row(i)...))
	}
	c.root = c.tree.Root(uint64(s.domain))
	return c
}

func (c *table) salt(i int) []byte { return c.salts[saltSize*i : saltSize*(i+1)] }

func (c *table) row(i int) []Elem {
	row := make([]Elem, len(c.columns))
	for j := range c.columns {
		row[j] = c.columns[j][i]
	}
	return row
}

func (c *table) open(i int) Row {
	return Row{c.row(i), c.salt(i), c.tree.Inclusion(uint64(i), c.tree.Size())}
}

// commit is the first half of FRI, which shows that values, one for each point
// of the domain, come from a polynomial below the composition's degree bound.
func (p *prover) commit(values []Ext) {
	// ANCHOR: commit
	// Each challenge is drawn after the layer it folds is committed.
	offset := generator
	for fold := range p.s.folds {
		if fold > 0 {
			tree, half := &mlog.Tree{}, len(values)/2
			for i := range half {
				tree.Append(pairLeaf([2]Ext{values[i], values[i+half]}))
			}
			root := tree.Root(uint64(half))
			p.t.Append("layer", root[:])
			p.layers, p.trees = append(p.layers, values), append(p.trees, tree)
			p.proof.Layers = append(p.proof.Layers, root)
		}
		values = foldAll(values, offset, challengeExt(p.t))
		offset = offset.Mul(offset)
	}
	// An honest prover is left with the same value everywhere.
	p.proof.Final = values[0]
	p.t.Append("final", leaf(nil, p.proof.Final.A, p.proof.Final.B))
	p.seed = p.t.Challenge("work", 32)
	// ANCHOR_END: commit
}

// grind does the proof of work.
func (p *prover) grind() uint64 {
	nonce := uint64(0)
	for !worked(p.seed, nonce) {
		nonce++
	}
	return nonce
}

// open answers the queries, which follow from the nonce.
func (p *prover) open(nonce uint64) *Proof {
	proof := p.proof
	proof.Nonce = nonce
	p.t.Append("nonce", binary.BigEndian.AppendUint64(nil, nonce))
	for _, index := range queryIndexes(p.t, p.s) {
		var q Query
		for k, i := range p.s.positions(index) {
			q.Rows[k] = p.trace.open(i)
			if p.extra != nil {
				q.Extra = append(q.Extra, p.extra.open(i))
			}
			if k < 2 {
				q.Masks[k] = p.mask.open(i)
			}
		}
		position := index
		for l, layer := range p.layers {
			half := len(layer) / 2
			position %= half
			q.Pairs = append(q.Pairs, Pair{[2]Ext{layer[position], layer[position+half]},
				p.trees[l].Inclusion(uint64(position), uint64(half))})
		}
		proof.Queries = append(proof.Queries, q)
	}
	return &proof
}

// evaluate computes the composition on the whole domain.
func evaluate(c *composition, s sizes, trace, extra, mask *table) []Ext {
	xs := make([]Elem, s.domain)
	x, w := generator, rootOfUnity(s.domain)
	for i := range xs {
		xs[i] = x
		x = x.Mul(w)
	}
	// x^length takes only domain/length different values on the domain.
	step := s.domain / s.length
	divisors := make([]Elem, step)
	for i := range divisors {
		divisors[i] = xs[i].Exp(uint64(s.length)).Sub(1)
	}
	divisors = invertAll(divisors)
	boundaries := make([][]Elem, len(c.rows))
	for j, row := range c.rows {
		differences := make([]Elem, s.domain)
		for i := range xs {
			differences[i] = xs[i].Sub(row)
		}
		boundaries[j] = invertAll(differences)
	}

	public := make([][]Elem, len(c.public))
	for j, coefficients := range c.public {
		public[j] = extend(coefficients, s.domain, generator)
	}

	out := make([]Ext, s.domain)
	shift := generator.Exp(uint64(s.composition - s.trace))
	shiftStep := w.Exp(uint64(s.composition - s.trace))
	p := point{boundary: make([]Elem, len(c.rows)), public: make([]Elem, len(public))}
	for i := range out {
		p.shift, p.zeros = shift, xs[i].Sub(c.last).Mul(divisors[i%step])
		for j := range boundaries {
			p.boundary[j] = boundaries[j][i]
		}
		for j := range public {
			p.public[j] = public[j][i]
		}
		masked := Ext{mask.columns[0][i], mask.columns[1][i]}
		row, next := trace.row(i), trace.row((i+step)%s.domain)
		if extra != nil {
			row, next = append(row, extra.row(i)...), append(next, extra.row((i+step)%s.domain)...)
		}
		out[i] = c.at(p, row, next, masked)
		shift = shift.Mul(shiftStep)
	}
	return out
}
