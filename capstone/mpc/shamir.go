package mpc

import (
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"slices"

	"github.com/muratcanozdemir/data_structures/capstone/stark"
)

// Elem is a number modulo the prime stark.P, in which secrets and shares are.
type Elem = stark.Elem

// Point is one share: the polynomial's value at X, the number of the party that
// holds it, from 1.
type Point struct {
	X int
	Y Elem
}

// ErrTooManyWrong means the shares are not those of one polynomial even when as
// many as can be corrected are set aside.
var ErrTooManyWrong = errors.New("mpc: too many wrong shares")

// Random is a number chosen uniformly.
func Random() Elem {
	for {
		var b [8]byte
		rand.Read(b[:]) // never fails
		if n := binary.LittleEndian.Uint64(b[:]); n < stark.P {
			return Elem(n)
		}
	}
}

// evaluate is a polynomial, the constant first, at x.
func evaluate(coefficients []Elem, x Elem) Elem {
	var y Elem
	for _, coefficient := range slices.Backward(coefficients) {
		y = y.Mul(x).Add(coefficient)
	}
	return y
}

// ANCHOR: split

// Split shares a secret among n parties so that any threshold+1 of them can
// recover it: the shares are points of a polynomial of that degree whose
// constant is the secret and whose other coefficients are random.
func Split(secret Elem, threshold, n int) ([]Point, error) {
	if threshold < 0 || n <= threshold || uint64(n) >= stark.P {
		return nil, fmt.Errorf("mpc: cannot need %d of %d shares", threshold+1, n)
	}
	coefficients := []Elem{secret}
	for range threshold {
		coefficients = append(coefficients, Random())
	}
	shares := make([]Point, n)
	for i := range shares {
		shares[i] = Point{i + 1, evaluate(coefficients, Elem(i+1))}
	}
	return shares, nil
}

// ANCHOR_END: split

// ANCHOR: lagrange

// lagrange is the weights by which the values at xs of a polynomial of degree
// below len(xs) add up to its value at zero.
func lagrange(xs []int) []Elem {
	weights := make([]Elem, len(xs))
	for i, xi := range xs {
		top, bottom := Elem(1), Elem(1)
		for j, xj := range xs {
			if i != j {
				top = top.Mul(Elem(xj))
				bottom = bottom.Mul(Elem(xj).Sub(Elem(xi)))
			}
		}
		weights[i] = top.Mul(bottom.Inv())
	}
	return weights
}

// Combine recovers the secret from shares, which must be right and at least
// threshold+1 of them: fewer give some other number, with no sign of it.
func Combine(shares []Point) Elem {
	xs := make([]int, len(shares))
	for i, s := range shares {
		xs[i] = s.X
	}
	var secret Elem
	for i, w := range lagrange(xs) {
		secret = secret.Add(w.Mul(shares[i].Y))
	}
	return secret
}

// ANCHOR_END: lagrange

// ANCHOR: correct

// Correct recovers the secret though some shares are wrong, and says which. With
// n shares of a polynomial of degree t it can put right e = (n-t-1)/2 of them.
//
// This is Berlekamp and Welch's method. Let E be a polynomial that is zero at
// the wrong shares. Then Q = P*E has Q(x) = y*E(x) at every share, right or
// wrong: equations that are linear in the unknown coefficients of Q and E. Any
// solution gives P = Q/E.
func Correct(shares []Point, threshold int) (secret Elem, wrong []int, err error) {
	n := len(shares)
	if threshold < 0 || n <= threshold {
		return 0, nil, fmt.Errorf("mpc: %d shares, and %d are needed", n, threshold+1)
	}
	e := (n - threshold - 1) / 2
	// The unknowns are the threshold+e+1 coefficients of Q and the e of E below
	// its leading one, which is 1.
	q := threshold + e + 1
	rows := make([][]Elem, n)
	for i, s := range shares {
		row := make([]Elem, q+e+1)
		x, power := Elem(s.X), Elem(1)
		for j := range q {
			row[j] = power
			if j < e {
				row[q+j] = Elem(0).Sub(s.Y.Mul(power))
			}
			if j == e {
				row[q+e] = s.Y.Mul(power) // the right side, y*x^e
			}
			power = power.Mul(x)
		}
		rows[i] = row
	}
	solution, ok := solve(rows, q+e)
	if !ok {
		return 0, nil, ErrTooManyWrong
	}
	p, ok := divide(solution[:q], append(solution[q:], 1))
	if !ok {
		return 0, nil, ErrTooManyWrong
	}
	for _, s := range shares {
		if evaluate(p, Elem(s.X)) != s.Y {
			wrong = append(wrong, s.X)
		}
	}
	if len(wrong) > e {
		return 0, nil, ErrTooManyWrong
	}
	return p[0], wrong, nil
}

// ANCHOR_END: correct

// solve is Gaussian elimination on rows of unknowns coefficients and a right
// side. Where there are many solutions, the free unknowns are zero.
func solve(rows [][]Elem, unknowns int) ([]Elem, bool) {
	var pivots []int
	r := 0
	for c := 0; c < unknowns && r < len(rows); c++ {
		p := r
		for p < len(rows) && rows[p][c] == 0 {
			p++
		}
		if p == len(rows) {
			continue
		}
		rows[r], rows[p] = rows[p], rows[r]
		inverse := rows[r][c].Inv()
		for j := range rows[r] {
			rows[r][j] = rows[r][j].Mul(inverse)
		}
		for i := range rows {
			if f := rows[i][c]; i != r && f != 0 {
				for j := range rows[i] {
					rows[i][j] = rows[i][j].Sub(f.Mul(rows[r][j]))
				}
			}
		}
		pivots = append(pivots, c)
		r++
	}
	for _, row := range rows[r:] {
		if row[unknowns] != 0 {
			return nil, false // 0 = something
		}
	}
	solution := make([]Elem, unknowns)
	for i, c := range pivots {
		solution[c] = rows[i][unknowns]
	}
	return solution, true
}

// divide is a/b for a monic b, if it leaves no remainder.
func divide(a, b []Elem) ([]Elem, bool) {
	rest := append([]Elem{}, a...)
	quotient := make([]Elem, len(a)-len(b)+1)
	for i := len(quotient) - 1; i >= 0; i-- {
		quotient[i] = rest[i+len(b)-1]
		for j, c := range b {
			rest[i+j] = rest[i+j].Sub(quotient[i].Mul(c))
		}
	}
	for _, c := range rest {
		if c != 0 {
			return nil, false
		}
	}
	return quotient, true
}
