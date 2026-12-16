package distsql

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"math"
	"slices"

	"github.com/muratcanozdemir/data_structures/capstone/gobs"
	"github.com/muratcanozdemir/data_structures/capstone/ring"
)

const virtualNodes = 100

type arc = ring.Arc

// covers reports whether any of arcs, which are in order, holds hash.
func covers(arcs []arc, hash uint64) bool {
	i, _ := slices.BinarySearchFunc(arcs, hash, func(a arc, h uint64) int { return cmp.Compare(a.Hi, h) })
	return i < len(arcs) && arcs[i].Lo <= hash
}

// join returns both sets of arcs, which do not overlap, as one.
func join(a, b []arc) []arc {
	all := slices.SortedFunc(slices.Values(append(slices.Clone(a), b...)),
		func(x, y arc) int { return cmp.Compare(x.Lo, y.Lo) })
	out := all[:0]
	for _, next := range all {
		if n := len(out); n > 0 && out[n-1].Hi+1 == next.Lo {
			out[n-1].Hi = next.Hi
		} else {
			out = append(out, next)
		}
	}
	return out
}

// without returns what is in from but not in gone. Each arc of gone lies within
// one of from.
func without(from, gone []arc) []arc {
	var out []arc
	for _, a := range from {
		lo, more := a.Lo, true
		for _, g := range gone {
			if g.Lo < a.Lo || g.Hi > a.Hi {
				continue
			}
			if g.Lo > lo {
				out = append(out, arc{Lo: lo, Hi: g.Lo - 1})
			}
			lo, more = g.Hi+1, g.Hi != a.Hi
		}
		if more {
			out = append(out, arc{Lo: lo, Hi: a.Hi})
		}
	}
	return out
}

// halve cuts arcs into two sets that cover about as much each.
func halve(arcs []arc) (keep, give []arc) {
	var width uint64
	for _, a := range arcs {
		width += a.Hi - a.Lo // cannot overflow: the arcs do not overlap
	}
	left := width / 2
	for i, a := range arcs {
		if a.Hi-a.Lo >= left {
			if a.Hi == a.Lo {
				return arcs[:i+1], arcs[i+1:]
			}
			cut := a.Lo + min(left, a.Hi-a.Lo-1)
			return append(slices.Clone(arcs[:i]), arc{Lo: a.Lo, Hi: cut}),
				append([]arc{{Lo: cut + 1, Hi: a.Hi}}, arcs[i+1:]...)
		}
		left -= a.Hi - a.Lo
	}
	return arcs, nil
}

// share is the fraction of the hash space that arcs cover.
func share(arcs []arc) float64 {
	var total float64
	for _, a := range arcs {
		total += float64(a.Hi-a.Lo) + 1
	}
	return total / (float64(math.MaxUint64) + 1)
}

// shardMap says which shard serves which hashes. Epoch counts the moves.
type shardMap struct {
	Epoch uint64
	Arcs  map[string][]arc
}

// initialMap places the shards that are not spare on a ring.
func initialMap(config Config) (shardMap, error) {
	var used []string
	for _, name := range slices.Sorted(maps.Keys(config.Shards)) {
		if !slices.Contains(config.Spare, name) {
			used = append(used, name)
		}
	}
	for _, name := range config.Spare {
		if _, ok := config.Shards[name]; !ok {
			return shardMap{}, fmt.Errorf("spare shard %q is not in the config", name)
		}
	}
	if len(used) == 0 {
		return shardMap{}, fmt.Errorf("every shard is spare")
	}
	m := shardMap{Arcs: ring.New(used, virtualNodes).Arcs()}
	for name, arcs := range m.Arcs {
		m.Arcs[name] = join(arcs, nil)
	}
	return m, nil
}

func (m shardMap) clone() shardMap { return shardMap{m.Epoch, maps.Clone(m.Arcs)} }

// owner is the shard that serves key.
func (m shardMap) owner(key string) string {
	hash := ring.Hash(key)
	for name, arcs := range m.Arcs { // the arcs do not overlap, so one matches
		if covers(arcs, hash) {
			return name
		}
	}
	return ""
}

// serving lists the shards that have any keys, sorted.
func (m shardMap) serving() []string {
	var out []string
	for name, arcs := range m.Arcs {
		if len(arcs) > 0 {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}

func (s *Server) placement() shardMap {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.placed
}

// refresh asks the oracle for the map, and returns it and any move under way.
func (s *Server) refresh(ctx context.Context) (shardMap, move, error) {
	out, err := s.call(ctx, oracleGroup, request{Op: "map"})
	if err != nil {
		return shardMap{}, move{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if out.Map.Epoch > s.placed.Epoch {
		s.placed = out.Map
	}
	return s.placed, out.Moving, nil
}

// metadata is what the oracle group keeps.
type metadata struct {
	Time   uint64
	Map    shardMap
	Moving move // Epoch is zero if there is none
}

// oracle hands out timestamps, each greater than all before it, and records
// which shard serves what. Moves are made one at a time.
type oracle struct {
	initial shardMap
	state   metadata
	applied uint64
	trace   *Trace
}

func newOracle(initial shardMap) *oracle {
	return &oracle{initial: initial, state: metadata{Map: initial.clone()}}
}

// Apply implements group.Machine. A command of one byte asks for a timestamp;
// anything longer is a move to begin, or to record as finished.
func (o *oracle) Apply(index uint64, data []byte) (any, error) {
	o.applied = index
	if len(data) <= 1 {
		o.state.Time += uint64(len(data))
		if o.trace != nil && len(data) == 1 {
			o.trace.applied(event{Kind: "time", Group: oracleGroup, Index: index, Time: o.state.Time})
		}
		return o.state.Time, nil
	}
	var m move
	if err := gobs.Decode(data, &m); err != nil {
		return nil, err
	}
	if m.Done {
		o.finish(m.Epoch)
		if o.trace != nil {
			o.trace.applied(event{Kind: "done", Group: oracleGroup, Index: index, Move: m})
		}
		return outcome{OK: true}, nil
	}
	result := outcome{OK: o.begin(m)}
	if o.trace != nil {
		if result.OK {
			m = o.state.Moving // with the arcs that were chosen
		}
		o.trace.applied(event{Kind: "move", Group: oracleGroup, Index: index, Outcome: result, Move: m})
	}
	return result, nil
}

// begin starts a move that was proposed by someone who saw the map at epoch
// m.Epoch-1. Saying which keeps a late copy from moving things a second time.
func (o *oracle) begin(m move) bool {
	now := o.state.Moving
	if now.Epoch != 0 {
		return now.Epoch == m.Epoch && now.From == m.From && now.To == m.To && now.Half == m.Half
	}
	_, known := o.state.Map.Arcs[m.From]
	if m.Epoch != o.state.Map.Epoch+1 || m.From == m.To || !known || len(o.state.Map.Arcs[m.From]) == 0 {
		return false
	}
	m.Arcs = o.state.Map.Arcs[m.From]
	if m.Half {
		if _, m.Arcs = halve(m.Arcs); len(m.Arcs) == 0 {
			return false
		}
	}
	o.state.Moving = m
	return true
}

// finish puts a move that both shards have carried out into the map.
func (o *oracle) finish(epoch uint64) {
	m := o.state.Moving
	if m.Epoch != epoch || epoch == 0 {
		return
	}
	next := o.state.Map.clone()
	next.Epoch = epoch
	next.Arcs[m.From] = without(next.Arcs[m.From], m.Arcs)
	next.Arcs[m.To] = join(next.Arcs[m.To], m.Arcs)
	o.state.Map, o.state.Moving = next, move{}
}

func (o *oracle) Applied() uint64           { return o.applied }
func (o *oracle) Close() error              { return nil }
func (o *oracle) Snapshot() ([]byte, error) { return gobs.Encode(o.state) }

func (o *oracle) Restore(index uint64, snapshot []byte) error {
	if index <= o.applied {
		return nil
	}
	o.applied = index
	state := metadata{}
	if err := gobs.Decode(snapshot, &state); err != nil {
		// From before the oracle kept the map: the time is all there is.
		state = metadata{Map: o.initial.clone()}
		if err := gobs.Decode(snapshot, &state.Time); err != nil {
			return err
		}
	}
	o.state = state
	return nil
}
