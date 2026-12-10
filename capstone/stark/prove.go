package stark

import (
	"crypto/rand"
	"errors"
	"fmt"

	"github.com/muratcanozdemir/data_structures/capstone/mlog"
	"github.com/muratcanozdemir/data_structures/capstone/transcript"
)

// Prove proves that the trace, given as rows, satisfies the AIR.
func Prove(air AIR, trace [][]Elem) (*Proof, error) {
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
	for i := range len(trace) - 1 {
		for j, v := range air.Transition(trace[i], trace[i+1]) {
			if v != 0 {
				return fmt.Errorf("stark: constraint %d fails after row %d", j, i)
			}
		}
	}
	for _, b := range air.Boundary {
		if trace[b.Row][b.Column] != b.Value {
			return errors.New("stark: a boundary value is wrong")
		}
	}
	return nil
}

// prove does not check the trace, so that tests can try to cheat.
func prove(air AIR, trace [][]Elem) (*Proof, error) {
	s, err := sizesFor(air, len(trace))
	if err != nil {
		return nil, err
	}
	return proveColumns(air, s, extendTrace(s, air.Width, trace)), nil
}

// ANCHOR: extend

// extendTrace turns each column of the trace into the polynomial through its
// values, plus a random multiple of x^length - 1. That is zero on the trace's
// points, so the rows are unchanged, and random everywhere else. The last
// column returned is random throughout: the mask.
func extendTrace(s sizes, width int, trace [][]Elem) [][]Elem {
	columns := make([][]Elem, width+1)
	for c := range width {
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
	columns[width] = extend(randomElems(s.composition), s.domain, generator)
	return columns
}

// ANCHOR_END: extend

// proveColumns commits to the extended columns and runs the rest of the proof.
func proveColumns(air AIR, s sizes, columns [][]Elem) *Proof {
	t := begin(air, s.length)
	table := commitColumns(s, columns)
	t.Append("trace", table.root[:])
	values := evaluate(newComposition(t, air, s), s, columns, table.row)
	return proveLowDegree(t, s, table, values)
}

// table is the committed columns, ready to be opened row by row.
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

// proveLowDegree is FRI: it shows that values, one for each point of the
// domain, come from a polynomial below the composition's degree bound. Then it
// opens what the verifier asks for.
func proveLowDegree(t *transcript.Transcript, s sizes, table *table, values []Elem) *Proof {
	proof := &Proof{Trace: table.root}

	// ANCHOR: commit
	// Each challenge is drawn after the layer it folds is committed.
	var layers [][]Elem
	var trees []*mlog.Tree
	offset := generator
	for fold := range s.folds {
		if fold > 0 {
			tree, half := &mlog.Tree{}, len(values)/2
			for i := range half {
				tree.Append(leaf(nil, values[i], values[i+half]))
			}
			root := tree.Root(uint64(half))
			t.Append("layer", root[:])
			layers, trees = append(layers, values), append(trees, tree)
			proof.Layers = append(proof.Layers, root)
		}
		values = foldAll(values, offset, challengeElem(t))
		offset = offset.Mul(offset)
	}
	// An honest prover is left with the same value everywhere.
	proof.Final = values[0]
	t.Append("final", leaf(nil, proof.Final))
	// ANCHOR_END: commit

	for _, index := range queryIndexes(t, s) {
		var q Query
		for k, i := range s.positions(index) {
			q.Rows[k] = table.open(i)
		}
		position := index
		for l, layer := range layers {
			half := len(layer) / 2
			position %= half
			q.Pairs = append(q.Pairs, Pair{[2]Elem{layer[position], layer[position+half]},
				trees[l].Inclusion(uint64(position), uint64(half))})
		}
		proof.Queries = append(proof.Queries, q)
	}
	return proof
}

// evaluate computes the composition on the whole domain.
func evaluate(c *composition, s sizes, columns [][]Elem, rowAt func(int) []Elem) []Elem {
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

	out := make([]Elem, s.domain)
	shift := generator.Exp(uint64(s.composition - s.trace))
	shiftStep := w.Exp(uint64(s.composition - s.trace))
	p := point{boundary: make([]Elem, len(c.rows))}
	width := c.air.Width
	for i := range out {
		p.shift, p.zeros = shift, xs[i].Sub(c.last).Mul(divisors[i%step])
		for j := range boundaries {
			p.boundary[j] = boundaries[j][i]
		}
		row := rowAt(i)
		out[i] = c.at(p, row[:width], rowAt((i + step) % s.domain)[:width], columns[width][i])
		shift = shift.Mul(shiftStep)
	}
	return out
}
