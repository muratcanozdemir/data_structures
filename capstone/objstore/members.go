package objstore

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/gossip"
	"github.com/muratcanozdemir/data_structures/capstone/ring"
)

// ANCHOR: gossip

// member is what one node tells another about a third.
type member struct {
	Beat    uint64 `json:"beat"`
	Address string `json:"address"`
}

type news map[string]member

// view is everything this node has heard.
func (s *Server) view(beats gossip.Heartbeats) news {
	out := news{}
	for id, beat := range beats {
		out[id] = member{beat, s.address(id)}
	}
	return out
}

// learn takes in another node's view and returns this one's. An address is
// believed if it comes with a later heartbeat than the one held.
func (s *Server) learn(other news) news {
	beats := gossip.Heartbeats{}
	for id, m := range other {
		beats[id] = m.Beat
	}
	s.mu.Lock()
	held, changed := s.detector.Merge(nil), false
	for id, m := range other {
		if _, fixed := s.config.Nodes[id]; !fixed && id != s.id && m.Beat > held[id] {
			changed = changed || s.addresses[id] != m.Address
			s.addresses[id] = m.Address
		}
	}
	s.mu.Unlock()
	if changed {
		s.saveBook()
	}
	return s.view(s.detector.Merge(beats))
}

// Gossip swaps views with one other node. This is how nodes that are not in the
// config become known, and how every node learns which others are running.
func (s *Server) Gossip(ctx context.Context) error {
	peer, beats := s.detector.Beat()
	if peer == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, s.options.CallTimeout)
	defer cancel()
	var theirs news
	if err := s.call(ctx, peer, "/shard/gossip", s.view(beats), &theirs); err != nil {
		return err
	}
	s.learn(theirs)
	return nil
}

// ANCHOR_END: gossip

func (s *Server) serveGossip(w http.ResponseWriter, r *http.Request) {
	var in news
	if !read(w, r, &in) {
		http.Error(w, "bad message", http.StatusBadRequest)
		return
	}
	json.NewEncoder(w).Encode(s.learn(in))
}

// address is where a node answers, or "" if nobody has said.
func (s *Server) address(id string) string {
	if a, ok := s.config.Nodes[id]; ok {
		return a
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.addresses[id]
}

// alive is a guess that a node is running now.
func (s *Server) alive(id string) bool { return s.detector.Alive(id) }

// dead reports whether a node has been silent long enough to give up on its
// shards.
func (s *Server) dead(id string) bool { return s.silentFor(id, s.options.DeadAfter) }

// silentFor reports whether there has been no news of a node for longer than
// that. One never heard of counts from when this node started.
func (s *Server) silentFor(id string, limit time.Duration) bool {
	silent, known := s.detector.Silent(id)
	if !known {
		silent = time.Since(s.began)
	}
	return id != s.id && silent > limit
}

// upFirst sorts the nodes that seem to be down after the others.
func (s *Server) upFirst(a, b string) int {
	switch x, y := s.alive(a), s.alive(b); {
	case x == y:
		return 0
	case x:
		return -1
	}
	return 1
}

// ANCHOR: place

// preference is every known node in the order a version's shards would go to
// them: clockwise round the ring, with the ones that seem to be down last.
func (s *Server) preference(version string) []string {
	order := ring.New(s.known(), virtualNodes).Successors(version)
	slices.SortStableFunc(order, s.upFirst)
	return order
}

// ANCHOR_END: place
