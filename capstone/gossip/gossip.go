// Package gossip detects failed nodes by spreading heartbeat counters between
// random pairs of peers. It does no networking itself.
package gossip

import (
	"maps"
	"math/rand/v2"
	"slices"
	"sync"
	"time"
)

// Heartbeats maps a node to the highest counter heard from it.
type Heartbeats map[string]uint64

// Detector is safe for concurrent use.
type Detector struct {
	// Rand, if set before the first Beat, makes the choice of peer repeatable.
	Rand *rand.Rand
	// Join, if set before the first Merge, takes in as a peer any node heard
	// of, not only those given to New.
	Join bool

	mu      sync.Mutex
	self    string
	peers   []string
	timeout time.Duration
	beats   Heartbeats
	changed map[string]time.Time
}

// New treats every peer as alive until timeout passes without news of it.
func New(self string, peers []string, timeout time.Duration) *Detector {
	d := &Detector{self: self, peers: peers, timeout: timeout,
		beats: Heartbeats{}, changed: map[string]time.Time{}}
	for _, peer := range peers {
		d.changed[peer] = time.Now()
	}
	// Starting from the clock keeps a restarted node ahead of its old self.
	d.beats[self] = uint64(time.Now().UnixMilli())
	return d
}

// Beat advances this node's heartbeat and picks a peer to exchange with.
func (d *Detector) Beat() (peer string, beats Heartbeats) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.beats[d.self]++
	if len(d.peers) > 0 {
		pick := rand.IntN
		if d.Rand != nil {
			pick = d.Rand.IntN
		}
		peer = d.peers[pick(len(d.peers))]
	}
	return peer, maps.Clone(d.beats)
}

// Merge takes in another node's view and returns this one's.
func (d *Detector) Merge(other Heartbeats) Heartbeats {
	d.mu.Lock()
	defer d.mu.Unlock()
	// In order, so that the peers are too and a seeded run repeats.
	for _, node := range slices.Sorted(maps.Keys(other)) {
		beat := other[node]
		if _, known := d.changed[node]; d.Join && !known && node != d.self {
			d.peers = append(d.peers, node)
		}
		if beat > d.beats[node] {
			// For this node it means a life before a restart, begun by a clock
			// that was ahead. Unless it counts on from there, the others take
			// it for dead until its own count catches up.
			d.beats[node] = beat
			if node != d.self {
				d.changed[node] = time.Now()
			}
		}
	}
	return maps.Clone(d.beats)
}

// Silent is how long since news of node, and false if there never was any.
func (d *Detector) Silent(node string) (time.Duration, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	at, known := d.changed[node]
	return time.Since(at), known
}

// Alive reports whether news of node is recent. It is a guess: a slow or
// partitioned node looks the same as a dead one.
func (d *Detector) Alive(node string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return node == d.self || time.Since(d.changed[node]) < d.timeout
}
