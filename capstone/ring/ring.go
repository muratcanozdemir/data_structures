// Package ring maps keys to shards by consistent hashing.
package ring

import (
	"cmp"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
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

func hash(s string) uint64 {
	sum := sha256.Sum256([]byte(s))
	return binary.BigEndian.Uint64(sum[:])
}
