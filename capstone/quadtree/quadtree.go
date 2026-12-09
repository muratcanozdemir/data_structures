// Package quadtree indexes points in a plane.
package quadtree

import (
	"math"

	"github.com/muratcanozdemir/data_structures/capstone/heap"
)

const (
	capacity = 8
	maxDepth = 20 // beyond this a leaf just grows, e.g. for identical points
)

// Point is a position with an identifier.
type Point struct {
	X, Y float64
	ID   int
}

// Tree covers a fixed rectangle.
type Tree struct {
	minX, minY, maxX, maxY float64
	depth                  int
	points                 []Point
	children               []*Tree
}

// New returns an empty tree over the rectangle.
func New(minX, minY, maxX, maxY float64) *Tree {
	return &Tree{minX: minX, minY: minY, maxX: maxX, maxY: maxY, depth: maxDepth}
}

// Insert stores p and reports whether it lies inside the tree.
func (t *Tree) Insert(p Point) bool {
	if p.X < t.minX || p.X > t.maxX || p.Y < t.minY || p.Y > t.maxY {
		return false
	}
	if t.children == nil {
		if len(t.points) < capacity || t.depth == 0 {
			t.points = append(t.points, p)
			return true
		}
		t.split()
	}
	return t.child(p).Insert(p)
}

func (t *Tree) split() {
	midX, midY := (t.minX+t.maxX)/2, (t.minY+t.maxY)/2
	for _, r := range [4][4]float64{
		{t.minX, t.minY, midX, midY}, {midX, t.minY, t.maxX, midY},
		{t.minX, midY, midX, t.maxY}, {midX, midY, t.maxX, t.maxY},
	} {
		t.children = append(t.children, &Tree{minX: r[0], minY: r[1], maxX: r[2], maxY: r[3], depth: t.depth - 1})
	}
	for _, p := range t.points {
		t.child(p).Insert(p)
	}
	t.points = nil
}

func (t *Tree) child(p Point) *Tree {
	i := 0
	if p.X >= (t.minX+t.maxX)/2 {
		i = 1
	}
	if p.Y >= (t.minY+t.maxY)/2 {
		i += 2
	}
	return t.children[i]
}

// distance from (x, y) to the closest part of the tree's rectangle.
func (t *Tree) distance(x, y float64) float64 {
	return math.Hypot(max(t.minX-x, 0, x-t.maxX), max(t.minY-y, 0, y-t.maxY))
}

// Within calls visit for every point no further than radius from (x, y).
func (t *Tree) Within(x, y, radius float64, visit func(p Point, distance float64)) {
	if t.distance(x, y) > radius {
		return
	}
	for _, p := range t.points {
		if d := math.Hypot(p.X-x, p.Y-y); d <= radius {
			visit(p, d)
		}
	}
	for _, c := range t.children {
		c.Within(x, y, radius, visit)
	}
}

// Nearest returns the closest point to (x, y), searching the most promising
// rectangles first; ok is false if the tree is empty.
func (t *Tree) Nearest(x, y float64) (best Point, ok bool) {
	queue := heap.New(func(a, b *Tree) bool { return a.distance(x, y) < b.distance(x, y) })
	queue.Push(t)
	closest := math.Inf(1)
	for {
		node, more := queue.Pop()
		if !more || node.distance(x, y) >= closest {
			return best, ok
		}
		for _, p := range node.points {
			if d := math.Hypot(p.X-x, p.Y-y); d < closest {
				best, closest, ok = p, d, true
			}
		}
		for _, c := range node.children {
			queue.Push(c)
		}
	}
}
