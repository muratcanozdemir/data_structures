// Package gossip detects failed nodes by spreading heartbeat counters between
// random pairs of peers. It does no networking itself.
package gossip

import (
	"maps"
	"math/rand/v2"
	"sync"
	"time"
)

// Heartbeats maps a node to the highest counter heard from it.
type Heartbeats map[string]uint64

// Detector is safe for concurrent use.
type Detector struct {
	// Rand, if set before the first Beat, makes the choice of peer repeatable.
	Rand *rand.Rand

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
	for node, beat := range other {
		if node != d.self && beat > d.beats[node] {
			d.beats[node] = beat
			d.changed[node] = time.Now()
		}
	}
	return maps.Clone(d.beats)
}

// Alive reports whether news of node is recent. It is a guess: a slow or
// partitioned node looks the same as a dead one.
func (d *Detector) Alive(node string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return node == d.self || time.Since(d.changed[node]) < d.timeout
}
