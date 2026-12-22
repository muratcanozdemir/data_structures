package autograd

import (
	"fmt"
	"math"
	"slices"
)

// Tensor is a matrix, and the gradient of the loss with respect to it.
type Tensor struct {
	Rows, Cols int
	Data, Grad []float64 // row by row

	back func() // adds to the operands' gradients what this one's implies
}

// New makes a matrix of zeros.
func New(rows, cols int) *Tensor {
	return &Tensor{Rows: rows, Cols: cols, Data: make([]float64, rows*cols), Grad: make([]float64, rows*cols)}
}

func (x *Tensor) row(i int) []float64  { return x.Data[i*x.Cols : (i+1)*x.Cols] }
func (x *Tensor) grow(i int) []float64 { return x.Grad[i*x.Cols : (i+1)*x.Cols] }

// ANCHOR: tape

// Tape records the operations of one calculation, in the order done.
type Tape struct{ made []*Tensor }

func (t *Tape) result(rows, cols int) *Tensor {
	out := New(rows, cols)
	t.made = append(t.made, out)
	return out
}

// Backward sets the gradients of everything that went into loss, which must be
// one number. Each result is visited after all that used it, so its gradient is
// complete when it is passed on. Gradients add up: a tensor used twice gets
// both shares, and parameters keep accumulating over several tapes.
func (t *Tape) Backward(loss *Tensor) {
	mustBe(len(loss.Data) == 1, "the loss is one number")
	loss.Grad[0] = 1
	for _, v := range slices.Backward(t.made) {
		v.back()
	}
}

// ANCHOR_END: tape

// mustBe stops on a mistake in the program, of shapes that do not fit.
func mustBe(ok bool, what string, args ...any) {
	if !ok {
		panic(fmt.Sprintf("autograd: "+what, args...))
	}
}

// ANCHOR: matmul

// MatMul is the matrix product. If C = AB, a change dA changes the loss by
// sum(dC * dL/dC), which comes to dA * (dL/dC)Bᵀ, and likewise for B.
func (t *Tape) MatMul(a, b *Tensor) *Tensor {
	mustBe(a.Cols == b.Rows, "%dx%d times %dx%d", a.Rows, a.Cols, b.Rows, b.Cols)
	out := t.result(a.Rows, b.Cols)
	for i := range a.Rows {
		to := out.row(i)
		for k, v := range a.row(i) {
			for j, w := range b.row(k) {
				to[j] += v * w
			}
		}
	}
	out.back = func() {
		for i := range a.Rows {
			g, ga := out.grow(i), a.grow(i)
			for k, v := range a.row(i) {
				gb := b.grow(k)
				for j, w := range b.row(k) {
					ga[k] += g[j] * w
					gb[j] += g[j] * v
				}
			}
		}
	}
	return out
}

// ANCHOR_END: matmul

// Add is a+b, where b has a's shape or is one row to be added to every row.
func (t *Tape) Add(a, b *Tensor) *Tensor {
	mustBe(a.Cols == b.Cols && (b.Rows == a.Rows || b.Rows == 1), "%dx%d plus %dx%d", a.Rows, a.Cols, b.Rows, b.Cols)
	out := t.result(a.Rows, a.Cols)
	// Where b's element for element i of a is.
	at := func(i int) int { return i % len(b.Data) }
	for i, v := range a.Data {
		out.Data[i] = v + b.Data[at(i)]
	}
	out.back = func() {
		for i, g := range out.Grad {
			a.Grad[i] += g
			b.Grad[at(i)] += g
		}
	}
	return out
}

// Mul multiplies every row of a by one row, element by element.
func (t *Tape) Mul(a, row *Tensor) *Tensor {
	mustBe(a.Cols == row.Cols && row.Rows == 1, "%dx%d by a row of %dx%d", a.Rows, a.Cols, row.Rows, row.Cols)
	out := t.result(a.Rows, a.Cols)
	for i, v := range a.Data {
		out.Data[i] = v * row.Data[i%a.Cols]
	}
	out.back = func() {
		for i, g := range out.Grad {
			a.Grad[i] += g * row.Data[i%a.Cols]
			row.Grad[i%a.Cols] += g * a.Data[i]
		}
	}
	return out
}

// unary applies a function to each element, given with its derivative.
func (t *Tape) unary(a *Tensor, f, slope func(float64) float64) *Tensor {
	out := t.result(a.Rows, a.Cols)
	for i, v := range a.Data {
		out.Data[i] = f(v)
	}
	out.back = func() {
		for i, g := range out.Grad {
			a.Grad[i] += g * slope(a.Data[i])
		}
	}
	return out
}

// Scale is k*a.
func (t *Tape) Scale(a *Tensor, k float64) *Tensor {
	return t.unary(a, func(v float64) float64 { return k * v }, func(float64) float64 { return k })
}

// GELU is x times the chance that a standard normal number is below x.
func (t *Tape) GELU(a *Tensor) *Tensor {
	below := func(v float64) float64 { return (1 + math.Erf(v/math.Sqrt2)) / 2 }
	return t.unary(a,
		func(v float64) float64 { return v * below(v) },
		func(v float64) float64 { return below(v) + v*math.Exp(-v*v/2)/math.Sqrt(2*math.Pi) })
}

// Transpose swaps rows and columns.
func (t *Tape) Transpose(a *Tensor) *Tensor {
	out := t.result(a.Cols, a.Rows)
	for i := range a.Rows {
		for j, v := range a.row(i) {
			out.Data[j*a.Rows+i] = v
		}
	}
	out.back = func() {
		for i := range a.Rows {
			for j := range a.Cols {
				a.Grad[i*a.Cols+j] += out.Grad[j*a.Rows+i]
			}
		}
	}
	return out
}

// Join puts matrices of equal height side by side.
func (t *Tape) Join(parts []*Tensor) *Tensor {
	cols := 0
	for _, p := range parts {
		mustBe(p.Rows == parts[0].Rows, "joining %d rows to %d", p.Rows, parts[0].Rows)
		cols += p.Cols
	}
	out := t.result(parts[0].Rows, cols)
	// each calls f with the places of every element of every part.
	each := func(f func(p *Tensor, from, to int)) {
		left := 0
		for _, p := range parts {
			for i := range p.Rows {
				for j := range p.Cols {
					f(p, i*p.Cols+j, i*cols+left+j)
				}
			}
			left += p.Cols
		}
	}
	each(func(p *Tensor, from, to int) { out.Data[to] = p.Data[from] })
	out.back = func() {
		each(func(p *Tensor, from, to int) { p.Grad[from] += out.Grad[to] })
	}
	return out
}

// Lookup takes rows of a table, one for each id. The table is used in few of
// its rows, and only those get a gradient.
func (t *Tape) Lookup(table *Tensor, ids []int) *Tensor {
	out := t.result(len(ids), table.Cols)
	for i, id := range ids {
		mustBe(id >= 0 && id < table.Rows, "row %d of %d", id, table.Rows)
		copy(out.row(i), table.row(id))
	}
	out.back = func() {
		for i, id := range ids {
			to := table.grow(id)
			for j, g := range out.grow(i) {
				to[j] += g
			}
		}
	}
	return out
}

// Normalize gives every row mean 0 and variance 1.
func (t *Tape) Normalize(a *Tensor) *Tensor {
	out := t.result(a.Rows, a.Cols)
	deviation := make([]float64, a.Rows)
	n := float64(a.Cols)
	for i := range a.Rows {
		var mean, variance float64
		for _, v := range a.row(i) {
			mean += v / n
		}
		for _, v := range a.row(i) {
			variance += (v - mean) * (v - mean) / n
		}
		deviation[i] = math.Sqrt(variance + 1e-5)
		for j, v := range a.row(i) {
			out.row(i)[j] = (v - mean) / deviation[i]
		}
	}
	out.back = func() {
		for i := range a.Rows {
			// Each input moves its own output, the mean and the deviation.
			var g, gy float64
			for j, v := range out.grow(i) {
				g += v / n
				gy += v * out.row(i)[j] / n
			}
			for j, v := range out.grow(i) {
				a.grow(i)[j] += (v - g - out.row(i)[j]*gy) / deviation[i]
			}
		}
	}
	return out
}

// softmax writes into p the exponentials of x, scaled to add up to 1.
func softmax(p, x []float64) {
	largest := x[0]
	for _, v := range x {
		largest = max(largest, v)
	}
	var sum float64
	for i, v := range x {
		p[i] = math.Exp(v - largest)
		sum += p[i]
	}
	for i := range x {
		p[i] /= sum
	}
}

// ANCHOR: attention

// CausalSoftmax turns row i of a square matrix into weights over the first i+1
// columns, and zeros after: what position i attends to is never what comes
// later.
func (t *Tape) CausalSoftmax(a *Tensor) *Tensor {
	mustBe(a.Rows == a.Cols, "%dx%d is not square", a.Rows, a.Cols)
	out := t.result(a.Rows, a.Cols)
	for i := range a.Rows {
		softmax(out.row(i)[:i+1], a.row(i)[:i+1])
	}
	out.back = func() {
		for i := range a.Rows {
			p, g := out.row(i)[:i+1], out.grow(i)
			var mean float64
			for j, v := range p {
				mean += v * g[j]
			}
			for j, v := range p {
				a.grow(i)[j] += v * (g[j] - mean)
			}
		}
	}
	return out
}

// ANCHOR_END: attention

// ANCHOR: loss

// CrossEntropy is how surprised the model was, on average, by the targets: the
// negative log of the probability it gave each. Each row of logits predicts one
// target; a target below 0 is not counted.
func (t *Tape) CrossEntropy(logits *Tensor, targets []int) *Tensor {
	mustBe(logits.Rows == len(targets), "%d rows for %d targets", logits.Rows, len(targets))
	out := t.result(1, 1)
	p := New(logits.Rows, logits.Cols)
	counted := 0
	for i, target := range targets {
		if target < 0 {
			continue
		}
		counted++
		softmax(p.row(i), logits.row(i))
		out.Data[0] -= math.Log(p.row(i)[target] + 1e-300)
	}
	mustBe(counted > 0, "nothing to predict")
	out.Data[0] /= float64(counted)
	out.back = func() {
		// The gradient is what was predicted less what was so.
		for i, target := range targets {
			if target < 0 {
				continue
			}
			to := logits.grow(i)
			for j, v := range p.row(i) {
				to[j] += out.Grad[0] * v / float64(counted)
			}
			to[target] -= out.Grad[0] / float64(counted)
		}
	}
	return out
}

// ANCHOR_END: loss
