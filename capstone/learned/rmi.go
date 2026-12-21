package learned

import (
	"fmt"
	"sort"
)

// A line fitted by least squares to keys scaled into [0, 1].
type model struct {
	x0, slope, y0 float64
}

func (m model) at(x float64) float64 { return m.y0 + m.slope*(x-m.x0) }

// fitModel fits y to x by least squares, around the mean of x so that the
// sums stay small.
func fitModel(xs, ys []float64) model {
	n := float64(len(xs))
	if n == 0 {
		return model{}
	}
	var mx, my float64
	for i := range xs {
		mx += xs[i]
		my += ys[i]
	}
	mx, my = mx/n, my/n
	var sxy, sxx float64
	for i := range xs {
		sxy += (xs[i] - mx) * (ys[i] - my)
		sxx += (xs[i] - mx) * (xs[i] - mx)
	}
	m := model{x0: mx, y0: my}
	if sxx > 0 {
		m.slope = sxy / sxx
	}
	return m
}

type rmiLeaf struct {
	model
	lo, hi int // the least and the most that the true position is above the model's guess, over the keys it was fitted to
}

// RMI is a recursive model index of two stages (Kraska and others, 2018): a
// line over all the keys chooses a leaf, and the leaf's own line guesses the
// position. Unlike the PGM, nothing bounds how far off a guess is: each leaf
// records the error it made on the keys it was fitted to, and a lookup
// searches that window, then checks that the answer is not at its edge and
// widens the window by doubling if it is, so the answer is always right and
// only its cost depends on the fit.
type RMI struct {
	keys   []uint64
	min    uint64
	span   float64
	root   model
	leaves []rmiLeaf
}

// NewRMI builds the index with the given number of leaf models, over strictly
// increasing keys.
func NewRMI(keys []uint64, leaves int) (*RMI, error) {
	if leaves < 1 {
		return nil, fmt.Errorf("learned: %d leaf models", leaves)
	}
	for i := 1; i < len(keys); i++ {
		if keys[i] <= keys[i-1] {
			return nil, fmt.Errorf("%w: %d at %d follows %d", ErrOrder, keys[i], i, keys[i-1])
		}
	}
	r := &RMI{keys: keys, leaves: make([]rmiLeaf, leaves)}
	if len(keys) == 0 {
		return r, nil
	}
	r.min, r.span = keys[0], float64(keys[len(keys)-1]-keys[0])
	xs, ys := make([]float64, len(keys)), make([]float64, len(keys))
	for i, k := range keys {
		xs[i], ys[i] = r.scale(k), float64(i)
	}
	r.root = fitModel(xs, ys)
	// The root is monotone, so each leaf gets a run of keys.
	start := 0
	for l := range r.leaves {
		end := start
		for end < len(keys) && r.route(keys[end]) == l {
			end++
		}
		if end == start { // no keys: guess where the next ones begin
			r.leaves[l] = rmiLeaf{model: model{y0: float64(start)}}
			continue
		}
		m := fitModel(xs[start:end], ys[start:end])
		leaf := rmiLeaf{model: m}
		for i := start; i < end; i++ {
			d := i - r.guess(m, keys[i])
			leaf.lo, leaf.hi = min(leaf.lo, d), max(leaf.hi, d)
		}
		r.leaves[l] = leaf
		start = end
	}
	return r, nil
}

func (r *RMI) scale(k uint64) float64 {
	if r.span == 0 {
		return 0
	}
	return float64(k-r.min) / r.span
}

func (r *RMI) route(k uint64) int {
	if k < r.min {
		return 0
	}
	l := int(r.root.at(r.scale(k)) * float64(len(r.leaves)) / float64(len(r.keys)))
	return clamp(l, 0, len(r.leaves)-1)
}

func (r *RMI) guess(m model, k uint64) int {
	return clamp(int(m.at(r.scale(k))+0.5), 0, len(r.keys))
}

// Len is the number of keys.
func (r *RMI) Len() int { return len(r.keys) }

// Bytes is what the models take: 32 bytes a leaf and 24 for the root.
func (r *RMI) Bytes() int { return 24 + 32*len(r.leaves) }

// Err is the width of the widest window a lookup starts from, in positions.
func (r *RMI) Err() int {
	w := 0
	for _, l := range r.leaves {
		w = max(w, l.hi-l.lo)
	}
	return w
}

// Search returns the position of the first key that is not below key, and
// whether that key is key.
func (r *RMI) Search(key uint64) (int, bool) {
	pos, _ := r.lower(key)
	return pos, pos < len(r.keys) && r.keys[pos] == key
}

// Cost is the number of keys that Search compares to find key.
func (r *RMI) Cost(key uint64) int { _, n := r.lower(key); return n }

func (r *RMI) lower(key uint64) (pos, cost int) {
	lookups.Inc("rmi")
	defer func() { probes.Add(float64(cost), "rmi") }()
	n := len(r.keys)
	if n == 0 {
		return 0, 0
	}
	leaf := r.leaves[r.route(key)]
	g := r.guess(leaf.model, key)
	lo, hi := clamp(g+leaf.lo, 0, n), clamp(g+leaf.hi+1, 0, n)
	above := func(i int) bool { cost++; return r.keys[i] >= key }
	pos = lo + sort.Search(hi-lo, func(i int) bool { return above(lo + i) })
	// A key that was not among those the model was fitted to can lie beyond its
	// window. The answer is at an edge of the window, or inside it.
	if pos == lo && lo > 0 && above(lo-1) {
		for step := 1; ; step *= 2 {
			j := max(0, lo-step)
			if j == 0 || !above(j) {
				return j + sort.Search(lo-j, func(i int) bool { return above(j + i) }), cost
			}
		}
	}
	if pos == hi && hi < n && !above(hi) {
		for step := 1; ; step *= 2 {
			j := min(n-1, hi+step)
			if j == n-1 || above(j) {
				return hi + sort.Search(j+1-hi, func(i int) bool { return above(hi + i) }), cost
			}
		}
	}
	return pos, cost
}
