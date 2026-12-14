package gateway

import (
	"cmp"
	"maps"
	"slices"
	"strings"

	"github.com/muratcanozdemir/data_structures/capstone/crdt"
	"github.com/muratcanozdemir/data_structures/capstone/sketch"
)

const (
	maxCandidates = 100 // clients tracked as possible heavy hitters
	keptRuns      = 4   // sketches of one gateway's runs, which are large
)

// ANCHOR: state
// State is what gateways share. Every part merges without conflict: counters
// and HyperLogLog by maximum, and each count-min sketch by taking the newer
// copy. Counters and sketches are kept by the run of the gateway that counted.
type State struct {
	Allowed, Limited crdt.GCounter
	Clients          sketch.HyperLogLog
	Sketches         map[string]*sketch.CountMin
	Candidates       map[string]bool
}

// ANCHOR_END: state

func newState() State {
	return State{crdt.GCounter{}, crdt.GCounter{}, sketch.NewHyperLogLog(),
		map[string]*sketch.CountMin{}, map[string]bool{}}
}

func (s *State) record(node, client string, allowed bool) {
	if allowed {
		s.Allowed.Add(node, 1)
	} else {
		s.Limited.Add(node, 1)
	}
	s.Clients.Add(client)
	if s.Sketches[node] == nil {
		s.Sketches[node] = sketch.NewCountMin()
	}
	s.Sketches[node].Add(client)
	if !s.Candidates[client] {
		s.Candidates[client] = true
		s.trim(2 * maxCandidates)
	}
}

func (s *State) merge(other State) {
	s.Allowed.Merge(other.Allowed)
	s.Limited.Merge(other.Limited)
	s.Clients.Merge(other.Clients)
	for node, theirs := range other.Sketches {
		if mine := s.Sketches[node]; theirs.Valid() && (mine == nil || theirs.Total > mine.Total) {
			s.Sketches[node] = theirs
		}
	}
	s.dropOldRuns()
	maps.Copy(s.Candidates, other.Candidates)
	s.trim(2 * maxCandidates)
}

// dropOldRuns keeps the sketches of each gateway's latest runs. The names of a
// gateway's runs sort by when they began.
func (s *State) dropOldRuns() {
	newer := map[string]int{}
	for _, run := range slices.Backward(slices.Sorted(maps.Keys(s.Sketches))) {
		gateway := run[:max(0, strings.LastIndexByte(run, '@'))]
		if newer[gateway]++; newer[gateway] > keptRuns {
			delete(s.Sketches, run)
		}
	}
}

func (s *State) clone() State {
	out := newState()
	out.merge(*s)
	for node, c := range out.Sketches {
		out.Sketches[node] = c.Clone()
	}
	return out
}

func (s *State) estimate(client string) (total uint64) {
	for _, c := range s.Sketches {
		total += c.Estimate(client)
	}
	return
}

// Client is a heavy hitter and its estimated number of requests.
type Client struct {
	Client   string `json:"client"`
	Requests uint64 `json:"requests"`
}

func (s *State) top(n int) []Client {
	out := make([]Client, 0, len(s.Candidates))
	for client := range s.Candidates {
		out = append(out, Client{client, s.estimate(client)})
	}
	slices.SortFunc(out, func(a, b Client) int {
		return cmp.Or(cmp.Compare(b.Requests, a.Requests), cmp.Compare(a.Client, b.Client))
	})
	return out[:min(n, len(out))]
}

// trim keeps only the busiest candidates once there are more than limit.
func (s *State) trim(limit int) {
	if len(s.Candidates) <= limit {
		return
	}
	keep := s.top(maxCandidates)
	clear(s.Candidates)
	for _, c := range keep {
		s.Candidates[c.Client] = true
	}
}
