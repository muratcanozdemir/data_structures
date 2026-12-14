// Package ring maps keys to shards by consistent hashing.
package ring

import (
	"cmp"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"math"
	"slices"
)

type point struct {
	hash  uint64
	shard string
}

// Ring is immutable and safe for concurrent use.
type Ring struct{ points []point }

// New places each shard on the ring replicas times.
func New(shards []string, replicas int) Ring {
	var r Ring
	for _, shard := range shards {
		for i := range replicas {
			r.points = append(r.points, point{hash(fmt.Sprintf("%s#%d", shard, i)), shard})
		}
	}
	slices.SortFunc(r.points, func(a, b point) int {
		return cmp.Or(cmp.Compare(a.hash, b.hash), cmp.Compare(a.shard, b.shard))
	})
	return r
}

// Shard returns the owner of key: the first point clockwise from it.
func (r Ring) Shard(key string) string {
	if len(r.points) == 0 {
		return ""
	}
	h := hash(key)
	i, _ := slices.BinarySearchFunc(r.points, h, func(p point, h uint64) int {
		return cmp.Compare(p.hash, h)
	})
	return r.points[i%len(r.points)].shard
}

// Successors returns every shard in the order met walking clockwise from key,
// each once. The first n are the usual replicas; the rest are stand-ins.
func (r Ring) Successors(key string) []string {
	h := hash(key)
	start, _ := slices.BinarySearchFunc(r.points, h, func(p point, h uint64) int {
		return cmp.Compare(p.hash, h)
	})
	var out []string
	seen := map[string]bool{}
	for i := range r.points {
		shard := r.points[(start+i)%len(r.points)].shard
		if !seen[shard] {
			seen[shard] = true
			out = append(out, shard)
		}
	}
	return out
}

func hash(s string) uint64 {
	sum := sha256.Sum256([]byte(s))
	return binary.BigEndian.Uint64(sum[:])
}

// Arc is a stretch of the hash space, both ends included.
type Arc struct{ Lo, Hi uint64 }

// Arcs returns the stretches of the hash space that each shard owns, in order.
func (r Ring) Arcs() map[string][]Arc {
	out := map[string][]Arc{}
	if len(r.points) == 0 {
		return out
	}
	lo := uint64(0)
	for _, p := range r.points {
		if p.hash >= lo { // two points may share a hash: the first has it
			out[p.shard] = append(out[p.shard], Arc{lo, p.hash})
			lo = p.hash + 1
		}
	}
	if last := r.points[len(r.points)-1].hash; last != math.MaxUint64 {
		out[r.points[0].shard] = append(out[r.points[0].shard], Arc{last + 1, math.MaxUint64})
	}
	return out
}

// Hash is where on the circle key falls.
func Hash(key string) uint64 { return hash(key) }
