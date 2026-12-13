package quadtree

import (
	"math"
	"math/rand/v2"
	"slices"
	"testing"
)

// Both searches must agree with looking at every point. Half the points are
// bunched together, so that the tree is deep in one corner.
func TestAgainstEveryPoint(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	tree := New(0, 0, 100, 100)
	var points []Point
	for i := range 2000 {
		side := 100.0
		if i%2 == 0 {
			side = 1
		}
		p := Point{rng.Float64() * side, rng.Float64() * side, i}
		if !tree.Insert(p) {
			t.Fatalf("refused %+v", p)
		}
		points = append(points, p)
	}
	for range 500 {
		x, y, radius := rng.Float64()*140-20, rng.Float64()*140-20, rng.Float64()*20
		var want, got []int
		closest := math.Inf(1)
		for _, p := range points {
			d := math.Hypot(p.X-x, p.Y-y)
			closest = min(closest, d)
			if d <= radius {
				want = append(want, p.ID)
			}
		}
		tree.Within(x, y, radius, func(p Point, d float64) {
			if d != math.Hypot(p.X-x, p.Y-y) {
				t.Errorf("wrong distance %v for %+v", d, p)
			}
			got = append(got, p.ID)
		})
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Fatalf("within %v of %v, %v: %d points, want %d", radius, x, y, len(got), len(want))
		}
		best, ok := tree.Nearest(x, y)
		if !ok || math.Hypot(best.X-x, best.Y-y) != closest {
			t.Fatalf("nearest to %v, %v: %+v, but one is %v away", x, y, best, closest)
		}
	}
}

func TestEdges(t *testing.T) {
	tree := New(0, 0, 1, 1)
	if _, ok := tree.Nearest(0, 0); ok {
		t.Error("found a point in an empty tree")
	}
	for _, p := range []Point{{X: -0.1}, {X: 1.1}, {Y: -0.1}, {Y: 1.1}} {
		if tree.Insert(p) {
			t.Errorf("accepted %+v, which is outside", p)
		}
	}
	// Points that no amount of splitting can separate.
	for i := range 100 {
		if !tree.Insert(Point{1, 1, i}) {
			t.Fatal("refused a corner")
		}
	}
	found := 0
	tree.Within(1, 1, 0, func(Point, float64) { found++ })
	if found != 100 {
		t.Errorf("%d of 100 identical points", found)
	}
}
