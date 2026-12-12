// Package stark proves that a computation was run correctly, to someone who
// does not run it, and without showing its intermediate values. It is a small
// STARK: the computation is written as constraints on a table of numbers, and
// the proof rests on nothing but a hash function.
package stark

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math/bits"

	"github.com/muratcanozdemir/data_structures/capstone/transcript"
)

// ANCHOR: air

// AIR (algebraic intermediate representation) describes a computation. Its run
// is a table, the trace, with one row for each step.
type AIR struct {
	Name   string // identifies Transition, which cannot be hashed itself
	Width  int    // the number of columns
	Degree int    // the highest degree of the constraints in the table's values

	// Transition returns one number for each constraint between a row and the
	// next. All of them are zero in a correct trace. public is the public
	// columns' values beside row; it is empty if there are none.
	Transition func(row, next, public []Elem) []Elem

	// Public are columns that the verifier knows as well as the prover, each as
	// long as the trace: which rule applies on which row, round constants, the
	// inputs being processed. The verifier's work grows with their length.
	Public [][]Elem

	// Boundary fixes single cells, such as an input or a result.
	Boundary []Boundary

	// Extra, if set, are more columns, filled in once the trace is committed to
	// and random challenges are known. Boundary counts them after the trace's.
	Extra *Extra
}

// ANCHOR: extra

// Extra is a second round of the proof. Some claims, such as "these two sets of
// rows are the same rows in another order", can only be checked with random
// numbers that the prover did not know when it wrote the trace.
type Extra struct {
	Width      int
	Challenges int // how many random numbers, from the large field

	// Columns fills the extra columns, a row for each row of the trace.
	Columns func(trace [][]Elem, challenges []Ext) [][]Elem

	// Transition returns more constraints, between a row of both tables and the
	// next. Their degree counts towards the AIR's.
	Transition func(row, next, extra, nextExtra, public []Elem, challenges []Ext) []Ext
}

// ANCHOR_END: extra

// columns is how many the prover commits to, in both rounds.
func (a AIR) columns() int {
	if a.Extra == nil {
		return a.Width
	}
	return a.Width + a.Extra.Width
}

// Boundary says that the trace has Value in this row and column.
type Boundary struct {
	Row, Column int
	Value       Elem
}

// ANCHOR_END: air

// ANCHOR: parameters

const (
	maxLength = 1 << 16
	maxDegree = 8
	blowup    = 8  // how many times more points are committed than the degree needs
	queries   = 73 // how many places the verifier looks at
	// The prover must find a number whose hash starts with this many zeros
	// before it learns where those places are.
	grindingBits = 20
	// Each query opens a column at four points at most. This many random
	// coefficients keep that many values from saying anything about the trace.
	hiding = 4 * queries
)

// sizes follow from the length of the trace.
type sizes struct {
	length      int // rows in the trace
	trace       int // degree bound of a column, once blinded
	composition int // degree bound of the combination that FRI tests
	domain      int // points committed to
	folds       int // halvings in FRI, down to a constant
}

func sizesFor(air AIR, length int) (sizes, error) {
	if length < 4 || length > maxLength || length&(length-1) != 0 {
		return sizes{}, fmt.Errorf("stark: length must be a power of two from 4 to %d", maxLength)
	}
	if air.Width < 1 || air.Degree < 1 || air.Degree > maxDegree || air.Transition == nil {
		return sizes{}, errors.New("stark: bad AIR")
	}
	if x := air.Extra; x != nil && (x.Width < 1 || x.Challenges < 0 || x.Columns == nil || x.Transition == nil) {
		return sizes{}, errors.New("stark: bad AIR")
	}
	for _, b := range air.Boundary {
		if b.Row < 0 || b.Row >= length || b.Column < 0 || b.Column >= air.columns() || b.Value >= P {
			return sizes{}, errors.New("stark: bad boundary")
		}
	}
	for _, column := range air.Public {
		if len(column) != length || !reduced(column...) {
			return sizes{}, errors.New("stark: bad public column")
		}
	}
	s := sizes{length: length}
	s.trace = nextPowerOfTwo(length + hiding)
	s.composition = nextPowerOfTwo(air.Degree * s.trace)
	s.domain = blowup * s.composition
	s.folds = bits.TrailingZeros(uint(s.composition))
	return s, nil
}

func nextPowerOfTwo(n int) int { return 1 << bits.Len(uint(n-1)) }

// ANCHOR_END: parameters

// ANCHOR: statement

// begin starts the transcript with everything the proof is about.
func begin(air AIR, length int) *transcript.Transcript {
	t := transcript.New("data_structures/stark")
	t.Append("name", []byte(air.Name))
	numbers := []uint64{uint64(air.Width), uint64(air.Degree), uint64(length), uint64(len(air.Boundary))}
	for _, b := range air.Boundary {
		numbers = append(numbers, uint64(b.Row), uint64(b.Column), uint64(b.Value))
	}
	if x := air.Extra; x != nil {
		numbers = append(numbers, uint64(x.Width), uint64(x.Challenges))
	}
	for _, n := range numbers {
		t.Append("number", binary.BigEndian.AppendUint64(nil, n))
	}
	t.Append("number", binary.BigEndian.AppendUint64(nil, uint64(len(air.Public))))
	for _, column := range air.Public {
		t.Append("public", leaf(nil, column...))
	}
	return t
}

// ANCHOR_END: statement

// challenges draws the numbers that the extra columns are built with.
func challenges(t *transcript.Transcript, air AIR) []Ext {
	if air.Extra == nil {
		return nil
	}
	out := make([]Ext, air.Extra.Challenges)
	for i := range out {
		out[i] = challengeExt(t)
	}
	return out
}

// challengeExt draws from the large field.
func challengeExt(t *transcript.Transcript) Ext {
	return Ext{challengeElem(t), challengeElem(t)}
}

// challengeElem is uniform: draws of P or above are thrown away.
func challengeElem(t *transcript.Transcript) Elem {
	for {
		if x := binary.BigEndian.Uint64(t.Challenge("element", 8)); x < P {
			return Elem(x)
		}
	}
}
