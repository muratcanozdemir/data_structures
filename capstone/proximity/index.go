// Package proximity answers "what is near me", "what starts with this" and
// "how do I get there" over a city map.
package proximity

import (
	"cmp"
	"errors"
	"math"
	"slices"
	"strings"

	"github.com/muratcanozdemir/data_structures/capstone/heap"
	"github.com/muratcanozdemir/data_structures/capstone/quadtree"
	"github.com/muratcanozdemir/data_structures/capstone/trie"
	"github.com/muratcanozdemir/data_structures/capstone/unionfind"
)

// ErrUnreachable means no streets connect the two points.
var ErrUnreachable = errors.New("no route between those points")

type edge struct {
	to     int
	length float64
}

// Index is built once from a City and is then safe for concurrent use.
type Index struct {
	city      City
	edges     [][]edge
	corners   *quadtree.Tree // corners that have a street
	places    *quadtree.Tree
	names     trie.Trie
	component []int // equal for corners that can reach each other
}

// NewIndex builds the search structures for a city.
func NewIndex(city City) *Index {
	var maxX, maxY float64
	for _, v := range city.Vertices {
		maxX, maxY = max(maxX, v.X), max(maxY, v.Y)
	}
	ix := &Index{
		city:    city,
		edges:   make([][]edge, len(city.Vertices)),
		corners: quadtree.New(-blockMetres, -blockMetres, maxX+blockMetres, maxY+blockMetres),
		places:  quadtree.New(-blockMetres, -blockMetres, maxX+blockMetres, maxY+blockMetres),
	}
	sets := unionfind.New(len(city.Vertices))
	for _, s := range city.Streets {
		a, b := city.Vertices[s[0]], city.Vertices[s[1]]
		length := math.Hypot(a.X-b.X, a.Y-b.Y)
		ix.edges[s[0]] = append(ix.edges[s[0]], edge{s[1], length})
		ix.edges[s[1]] = append(ix.edges[s[1]], edge{s[0], length})
		sets.Union(s[0], s[1])
	}
	for i, v := range city.Vertices {
		ix.component = append(ix.component, sets.Find(i))
		if len(ix.edges[i]) > 0 {
			ix.corners.Insert(quadtree.Point{X: v.X, Y: v.Y, ID: i})
		}
	}
	for i, p := range city.Places {
		ix.places.Insert(quadtree.Point{X: p.X, Y: p.Y, ID: i})
		ix.names.Insert(strings.ToLower(p.Name), i)
	}
	return ix
}

// Nearby is a place and its straight-line distance.
type Nearby struct {
	Place  Place
	Metres float64
}

// Near returns the places within radius metres of (x, y), closest first.
func (ix *Index) Near(x, y, radius float64) []Nearby {
	defer nearby.Time()(nil)
	var out []Nearby
	ix.places.Within(x, y, radius, func(p quadtree.Point, d float64) {
		out = append(out, Nearby{ix.city.Places[p.ID], d})
	})
	slices.SortFunc(out, func(a, b Nearby) int {
		return cmp.Or(cmp.Compare(a.Metres, b.Metres), cmp.Compare(a.Place.Name, b.Place.Name))
	})
	return out
}

// Complete returns up to limit places whose names start with prefix.
func (ix *Index) Complete(prefix string, limit int) []Place {
	var out []Place
	for _, id := range ix.names.Complete(strings.ToLower(prefix), limit) {
		out = append(out, ix.city.Places[id])
	}
	return out
}

// Route is a path along streets.
type Route struct {
	Corners  []int
	Metres   float64
	Expanded int // corners the search had to settle: its cost
}

// Route finds the shortest path between the corners nearest to two points. With
// useAStar the straight-line distance to the goal steers the search; it never
// overestimates, so the result is just as short as Dijkstra's.
func (ix *Index) Route(fromX, fromY, toX, toY float64, useAStar bool) (_ Route, err error) {
	defer routes.Time()(&err)
	from, okFrom := ix.corners.Nearest(fromX, fromY)
	to, okTo := ix.corners.Nearest(toX, toY)
	if !okFrom || !okTo || ix.component[from.ID] != ix.component[to.ID] {
		return Route{}, ErrUnreachable // known without searching
	}
	goal := ix.city.Vertices[to.ID]
	// ANCHOR: heuristic
	remaining := func(i int) float64 {
		if !useAStar {
			return 0
		}
		v := ix.city.Vertices[i]
		return math.Hypot(v.X-goal.X, v.Y-goal.Y)
	}
	// ANCHOR_END: heuristic
	type item struct {
		corner           int
		length, priority float64
	}
	queue := heap.New(func(a, b item) bool { return a.priority < b.priority })
	best := map[int]float64{from.ID: 0}
	previous := map[int]int{}
	queue.Push(item{from.ID, 0, remaining(from.ID)})
	var route Route
	for {
		current, ok := queue.Pop()
		if !ok {
			return Route{}, ErrUnreachable
		}
		if current.length > best[current.corner] {
			continue // stale: a shorter way here was found later
		}
		route.Expanded++
		if current.corner == to.ID {
			break
		}
		for _, e := range ix.edges[current.corner] {
			length := current.length + e.length
			if old, seen := best[e.to]; !seen || length < old {
				best[e.to], previous[e.to] = length, current.corner
				queue.Push(item{e.to, length, length + remaining(e.to)})
			}
		}
	}
	route.Metres = best[to.ID]
	for at := to.ID; ; at = previous[at] {
		route.Corners = append(route.Corners, at)
		if at == from.ID {
			break
		}
	}
	slices.Reverse(route.Corners)
	return route, nil
}
