// Package hnsw finds the vectors nearest to a query without comparing it with
// all of them, using a hierarchical navigable small world graph (Malkov and
// Yashunin, 2016). The answer is approximate: a near vector may be missed.
// Nearness is the cosine distance.
package hnsw

import (
	"encoding/binary"
	"fmt"
	"math"
	"math/rand/v2"
	"slices"

	"github.com/muratcanozdemir/data_structures/capstone/heap"
)

// Result is a stored vector and how far it is from the query: 0 for the same
// direction, 1 for unrelated, 2 for opposite.
type Result struct {
	ID       int
	Distance float32
}

func closer(a, b Result) bool {
	return a.Distance < b.Distance || a.Distance == b.Distance && a.ID < b.ID
}

func farther(a, b Result) bool { return closer(b, a) }

// Index is a set of vectors. Searches may run at once, but not while a vector
// is being added.
type Index struct {
	dim    int
	m      int // links per vector above the bottom layer; twice as many there
	build  int // candidates considered when a vector is added
	random *rand.Rand

	vectors [][]float32
	links   [][][]int // vector -> layer -> neighbours
	entry   int       // where every search starts: a vector on the top layer

	// Equal vectors share one place in the graph. Linked to each other they
	// would fill their lists with themselves and cut it into pieces.
	first map[string]int // contents -> the first ID holding them
	same  map[int][]int  // that ID -> the later ones
}

// New returns an empty index for vectors of dim numbers. A larger m or build
// finds more of the true neighbours and costs more memory or time; 16 and 200
// are usual. The same seed and the same additions give the same graph.
func New(dim, m, build int, seed uint64) *Index {
	if dim < 1 || m < 2 || build < 1 {
		panic(fmt.Sprintf("hnsw: bad parameters %d, %d, %d", dim, m, build))
	}
	return &Index{dim: dim, m: m, build: build, random: rand.New(rand.NewPCG(seed, seed)),
		first: map[string]int{}, same: map[int][]int{}}
}

// Len returns the number of vectors.
func (ix *Index) Len() int { return len(ix.vectors) }

// Vector returns the stored, unit length copy of vector id. Do not change it.
func (ix *Index) Vector(id int) []float32 { return ix.vectors[id] }

// unit returns a copy of v scaled to length 1; a zero vector stays zero.
func (ix *Index) unit(v []float32) []float32 {
	if len(v) != ix.dim {
		panic(fmt.Sprintf("hnsw: vector of %d numbers in an index of %d", len(v), ix.dim))
	}
	sum := 0.0
	for _, x := range v {
		sum += float64(x) * float64(x)
	}
	out := make([]float32, len(v))
	if sum > 0 {
		scale := float32(1 / math.Sqrt(sum))
		for i, x := range v {
			out[i] = x * scale
		}
	}
	return out
}

func (ix *Index) distance(q []float32, id int) Result {
	v := ix.vectors[id][:len(q)]
	var dot float32
	for i, x := range q {
		dot += x * v[i]
	}
	return Result{id, 1 - dot}
}

// ANCHOR: layer
// searchLayer walks one layer from the given starts, always following the
// closest vector not yet looked at, and returns the ef closest seen, nearest
// first. It stops when that vector is farther than all ef of them.
func (ix *Index) searchLayer(q []float32, starts []Result, ef, layer int) []Result {
	visited := map[int]bool{}
	next := heap.New(closer) // still to be followed
	best := heap.New(farther)
	var worst Result
	keep := func(r Result) {
		next.Push(r)
		best.Push(r)
		if best.Len() > ef {
			best.Pop()
		}
		worst, _ = best.Pop() // a look at the top
		best.Push(worst)
	}
	for _, r := range starts {
		visited[r.ID] = true
		keep(r)
	}
	for next.Len() > 0 {
		from, _ := next.Pop()
		if best.Len() == ef && closer(worst, from) {
			break
		}
		for _, id := range ix.links[from.ID][layer] {
			if visited[id] {
				continue
			}
			visited[id] = true
			if r := ix.distance(q, id); best.Len() < ef || closer(r, worst) {
				keep(r)
			}
		}
	}
	out := make([]Result, best.Len())
	for i := len(out) - 1; i >= 0; i-- {
		out[i], _ = best.Pop()
	}
	return out
}

// ANCHOR_END: layer

// ANCHOR: choose
// choose picks up to limit neighbours from candidates, which are sorted by
// distance from the vector being linked. A candidate closer to one already
// picked than to that vector can be reached through it, so it is passed over:
// this keeps links pointing in different directions, including the long ones
// that join clusters. Places left over go to the nearest passed over.
func (ix *Index) choose(candidates []Result, limit int) []int {
	var picked, passed []int
next:
	for _, c := range candidates {
		if len(picked) == limit {
			break
		}
		for _, p := range picked {
			if ix.distance(ix.vectors[c.ID], p).Distance < c.Distance {
				passed = append(passed, c.ID)
				continue next
			}
		}
		picked = append(picked, c.ID)
	}
	return append(picked, passed[:min(len(passed), limit-len(picked))]...)
}

// ANCHOR_END: choose

// contents returns the bytes of v, so that equal vectors can be told.
func contents(v []float32) string {
	out := make([]byte, 0, 4*len(v))
	for _, x := range v {
		out = binary.LittleEndian.AppendUint32(out, math.Float32bits(x))
	}
	return string(out)
}

// ANCHOR: add
// Add stores a copy of v and returns its ID: 0, 1, 2 and so on.
func (ix *Index) Add(v []float32) int {
	defer adds.Time()(nil)
	q := ix.unit(v)
	id := len(ix.vectors)
	ix.vectors = append(ix.vectors, q)
	key := contents(q)
	if twin, ok := ix.first[key]; ok {
		ix.same[twin] = append(ix.same[twin], id)
		ix.links = append(ix.links, nil) // not in the graph
		return id
	}
	ix.first[key] = id
	// Each layer holds about one in m of the vectors in the layer below.
	level := int(-math.Log(1-ix.random.Float64()) / math.Log(float64(ix.m)))
	ix.links = append(ix.links, make([][]int, level+1))
	if id == 0 {
		return id
	}
	top := len(ix.links[ix.entry]) - 1
	near := []Result{ix.distance(q, ix.entry)}
	for layer := top; layer > level; layer-- {
		near = ix.searchLayer(q, near, 1, layer)
	}
	for layer := min(level, top); layer >= 0; layer-- {
		near = ix.searchLayer(q, near, ix.build, layer)
		limit := ix.m
		if layer == 0 {
			limit *= 2
		}
		ix.links[id][layer] = ix.choose(near, ix.m)
		for _, other := range ix.links[id][layer] {
			back := append(ix.links[other][layer], id)
			if len(back) > limit {
				back = ix.shrink(other, back, limit)
			}
			ix.links[other][layer] = back
		}
	}
	if level > top {
		ix.entry = id
	}
	return id
}

// ANCHOR_END: add

// shrink drops links from a vector that has too many.
func (ix *Index) shrink(id int, links []int, limit int) []int {
	candidates := make([]Result, len(links))
	for i, other := range links {
		candidates[i] = ix.distance(ix.vectors[id], other)
	}
	slices.SortFunc(candidates, compare)
	return ix.choose(candidates, limit)
}

func compare(a, b Result) int {
	switch {
	case closer(a, b):
		return -1
	case closer(b, a):
		return 1
	}
	return 0
}

// Search returns about the k vectors closest to v, nearest first. It keeps ef
// candidates while it looks, at least k: more is slower and misses less.
func (ix *Index) Search(v []float32, k, ef int) []Result {
	defer searches.Time()(nil)
	q := ix.unit(v)
	if k <= 0 || len(ix.vectors) == 0 {
		return nil
	}
	near := []Result{ix.distance(q, ix.entry)}
	for layer := len(ix.links[ix.entry]) - 1; layer > 0; layer-- {
		near = ix.searchLayer(q, near, 1, layer)
	}
	near = ix.searchLayer(q, near, max(ef, k), 0)
	out := make([]Result, 0, k)
	for _, r := range near[:min(k, len(near))] {
		out = append(out, r)
		for _, id := range ix.same[r.ID] {
			out = append(out, Result{id, r.Distance})
		}
	}
	slices.SortFunc(out, compare)
	return out[:min(k, len(out))]
}

// Exact returns the k vectors closest to v by comparing it with every one.
func (ix *Index) Exact(v []float32, k int) []Result {
	q := ix.unit(v)
	if k <= 0 {
		return nil
	}
	best := heap.New(farther)
	for id := range ix.vectors {
		best.Push(ix.distance(q, id))
		if best.Len() > k {
			best.Pop()
		}
	}
	out := make([]Result, best.Len())
	for i := len(out) - 1; i >= 0; i-- {
		out[i], _ = best.Pop()
	}
	return out
}
