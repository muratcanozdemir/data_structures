package autograd

import (
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
)

// Config is the shape of a transformer.
type Config struct {
	Vocabulary int // kinds of token
	Context    int // most tokens it sees at once
	Dim        int // numbers that stand for a token
	Heads      int // of attention; Dim is split among them
	Layers     int
	// NoAttention leaves attention out, so that no position sees any other.
	NoAttention bool
	Seed        uint64
}

type norm struct{ gain, bias *Tensor }

type head struct{ query, key, value *Tensor }

type layer struct {
	before   norm
	heads    []head
	mix      *Tensor
	between  norm
	up, down *Tensor
	upBias   *Tensor
	downBias *Tensor
}

// Model is a transformer that predicts the next token, as in the GPT family.
type Model struct {
	Config
	tokens, positions *Tensor
	layers            []layer
	last              norm
	out               *Tensor
	params            []*Tensor
}

// NewModel makes a model with random weights.
func NewModel(c Config) (*Model, error) {
	if c.Vocabulary < 2 || c.Context < 1 || c.Dim < 1 || c.Heads < 1 || c.Dim%c.Heads != 0 || c.Layers < 0 {
		return nil, fmt.Errorf("autograd: cannot make a model of %+v", c)
	}
	m := &Model{Config: c}
	rng := rand.New(rand.NewPCG(c.Seed, 1))
	param := func(rows, cols int, spread float64) *Tensor {
		t := New(rows, cols)
		for i := range t.Data {
			t.Data[i] = rng.NormFloat64() * spread
		}
		m.params = append(m.params, t)
		return t
	}
	// Small enough that sums over an input of this width stay of size about 1.
	weights := func(rows, cols int) *Tensor { return param(rows, cols, 1/math.Sqrt(float64(rows))) }
	normal := func() norm {
		n := norm{param(1, c.Dim, 0), param(1, c.Dim, 0)}
		for i := range n.gain.Data {
			n.gain.Data[i] = 1
		}
		return n
	}
	m.tokens, m.positions = param(c.Vocabulary, c.Dim, 0.1), param(c.Context, c.Dim, 0.1)
	for range c.Layers {
		l := layer{before: normal()}
		size := c.Dim / c.Heads
		for range c.Heads {
			l.heads = append(l.heads, head{weights(c.Dim, size), weights(c.Dim, size), weights(c.Dim, size)})
		}
		l.mix, l.between = weights(c.Dim, c.Dim), normal()
		l.up, l.upBias = weights(c.Dim, 4*c.Dim), param(1, 4*c.Dim, 0)
		l.down, l.downBias = weights(4*c.Dim, c.Dim), param(1, c.Dim, 0)
		m.layers = append(m.layers, l)
	}
	m.last, m.out = normal(), weights(c.Dim, c.Vocabulary)
	return m, nil
}

// Parameters is how many numbers training changes.
func (m *Model) Parameters() int {
	n := 0
	for _, p := range m.params {
		n += len(p.Data)
	}
	return n
}

func (t *Tape) norm(x *Tensor, n norm) *Tensor { return t.Add(t.Mul(t.Normalize(x), n.gain), n.bias) }

// ANCHOR: transformer

// attend lets each position gather from those before it. Each makes a query and
// a key and a value; position i takes the values of the others in proportion to
// how well their keys match its query.
func (t *Tape) attend(x *Tensor, h head) *Tensor {
	query, key, value := t.MatMul(x, h.query), t.MatMul(x, h.key), t.MatMul(x, h.value)
	match := t.Scale(t.MatMul(query, t.Transpose(key)), 1/math.Sqrt(float64(key.Cols)))
	return t.MatMul(t.CausalSoftmax(match), value)
}

// Forward gives, for each position, a score for each token that might come
// next. A token begins as a row of the table plus one for its position. Each
// layer adds to it what attention gathers, and then what a two-layer network
// makes of that.
func (m *Model) Forward(t *Tape, ids []int) *Tensor {
	mustBe(len(ids) > 0 && len(ids) <= m.Context, "%d tokens, for a context of %d", len(ids), m.Context)
	places := make([]int, len(ids))
	for i := range places {
		places[i] = i
	}
	x := t.Add(t.Lookup(m.tokens, ids), t.Lookup(m.positions, places))
	for _, l := range m.layers {
		if !m.NoAttention {
			in := t.norm(x, l.before)
			var heads []*Tensor
			for _, h := range l.heads {
				heads = append(heads, t.attend(in, h))
			}
			x = t.Add(x, t.MatMul(t.Join(heads), l.mix))
		}
		hidden := t.GELU(t.Add(t.MatMul(t.norm(x, l.between), l.up), l.upBias))
		x = t.Add(x, t.Add(t.MatMul(hidden, l.down), l.downBias))
	}
	return t.MatMul(t.norm(x, m.last), m.out)
}

// ANCHOR_END: transformer

// Example is a sequence to learn from. Targets says, at each position, what
// should come next, or -1 where it does not matter.
type Example struct{ Tokens, Targets []int }

// ANCHOR: train

// Trainer improves a model by Adam (Kingma and Ba, 2015): each parameter moves
// against its gradient, by a step scaled to how large and how steady that
// gradient has been.
type Trainer struct {
	Model *Model
	Rate  float64

	mean, square [][]float64
	steps        int
}

const (
	keepMean   = 0.9
	keepSquare = 0.99
)

// Step learns from a batch, and returns the loss it had before doing so.
func (tr *Trainer) Step(batch []Example) (float64, error) {
	if len(batch) == 0 {
		return 0, errors.New("autograd: an empty batch")
	}
	m := tr.Model
	if tr.mean == nil {
		for _, p := range m.params {
			tr.mean = append(tr.mean, make([]float64, len(p.Data)))
			tr.square = append(tr.square, make([]float64, len(p.Data)))
		}
	}
	for _, p := range m.params {
		clear(p.Grad)
	}
	var loss float64
	for _, e := range batch {
		t := &Tape{}
		l := t.CrossEntropy(m.Forward(t, e.Tokens), e.Targets)
		// The share of this example in the batch's mean.
		share := t.Scale(l, 1/float64(len(batch)))
		t.Backward(share)
		loss += share.Data[0]
	}
	tr.steps++
	steps.Inc()
	// The averages start at zero; this undoes the pull towards it early on.
	undoMean, undoSquare := 1-math.Pow(keepMean, float64(tr.steps)), 1-math.Pow(keepSquare, float64(tr.steps))
	for i, p := range m.params {
		for j, g := range p.Grad {
			tr.mean[i][j] = keepMean*tr.mean[i][j] + (1-keepMean)*g
			tr.square[i][j] = keepSquare*tr.square[i][j] + (1-keepSquare)*g*g
			p.Data[j] -= tr.Rate * (tr.mean[i][j] / undoMean) / (math.Sqrt(tr.square[i][j]/undoSquare) + 1e-8)
		}
	}
	return loss, nil
}

// ANCHOR_END: train

// Generate continues a prompt by n tokens. At temperature 0 it takes the
// likeliest each time; above, it draws, the more freely the higher.
func (m *Model) Generate(prompt []int, n int, temperature float64, rng *rand.Rand) []int {
	out := append([]int{}, prompt...)
	p := make([]float64, m.Vocabulary)
	for range n {
		t := &Tape{}
		logits := m.Forward(t, out[max(0, len(out)-m.Context):])
		row := logits.row(logits.Rows - 1)
		next := 0
		if temperature <= 0 {
			for j, v := range row {
				if v > row[next] {
					next = j
				}
			}
		} else {
			for j := range row {
				row[j] /= temperature
			}
			softmax(p, row)
			for u := rng.Float64(); next < len(p)-1 && u >= p[next]; next++ {
				u -= p[next]
			}
		}
		out = append(out, next)
	}
	return out[len(prompt):]
}
