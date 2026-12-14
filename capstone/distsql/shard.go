package distsql

import (
	"bytes"
	"encoding/gob"
	"maps"
	"slices"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/bptree"
)

// history is how many timestamps behind the newest commit a version is kept.
const history = 100_000

// lockTTL is how long a prepared transaction may stay undecided before others
// may abort it. Getting this wrong costs retries, never correctness.
const lockTTL = 5 * time.Second

// version is the value of a key as of a commit; nil Value means deleted.
type version struct {
	Commit  uint64
	Value   []byte
	Deleted bool // gob cannot tell a nil value from an empty one
}

type write struct {
	Key    string
	Value  []byte
	Delete bool
}

// span is the key range from <= key < To.
type span struct{ From, To string }

func (s span) holds(key string) bool { return key >= s.From && key < s.To }

// prepared is what a transaction holds on a shard between the two phases: its
// writes, which block readers, and the ranges it read, which block writers.
type prepared struct {
	Start   uint64 // also the transaction's ID
	Primary string // the shard that records the decision
	Writes  []write
	Reads   []span
	At      uint64 // the log entry that prepared it
	Epoch   uint64 // of the map its coordinator went by
}

// lock identifies a transaction that is in someone's way.
type lock struct {
	Txn     uint64
	Primary string
}

// command changes a shard, through its Raft log.
type command struct {
	Op     string // prepare, commit, resolve, status, forget, freeze, install, release or accept
	Txn    prepared
	Commit uint64 // zero in resolve means abort
	Lapsed bool   // status: the leader has seen Txn, prepared at Txn.At, wait too long

	Move     move                 // of freeze, install, release and accept
	Versions map[string][]version // install: some of what is moving
	Newest   uint64               // install: the newest commit where it comes from
}

// outcome is what applying a command found.
type outcome struct {
	OK       bool
	Conflict *lock  // another transaction holds what was asked for
	Moved    bool   // prepare: the shard does not, or will not, hold all of this
	Commit   uint64 // status: when the transaction committed, if it did
	Pending  bool   // status: not yet decided
}

type shardState struct {
	Versions  map[string][]version
	Prepared  map[uint64]prepared
	Committed map[uint64]uint64 // at the primary only: start -> commit
	Aborted   map[uint64]bool   // so that a late prepare is refused
	Newest    uint64

	Placed bool   // false only in a snapshot from before shards could move
	Owned  []arc  // the hashes of the keys this shard serves
	Epoch  uint64 // of the last move that changed Owned
	Frozen *move  // what is on its way out
}

// shard is the state machine of one Raft group, held in memory and rebuilt from
// its snapshot and log.
type shard struct {
	initial []arc // what it owned before anything moved
	state   shardState
	applied uint64
	now     func() time.Duration
	since   map[uint64]time.Duration // transaction -> when this node applied its prepare

	name  string
	trace *Trace // nil unless someone is watching
}

func emptyState() shardState {
	return shardState{Versions: map[string][]version{}, Prepared: map[uint64]prepared{},
		Committed: map[uint64]uint64{}, Aborted: map[uint64]bool{}}
}

func newShard(now func() time.Duration, owned []arc) *shard {
	state := emptyState()
	state.Placed, state.Owned = true, owned
	return &shard{initial: owned, state: state, now: now, since: map[uint64]time.Duration{}}
}

// horizon is the oldest timestamp that can still be read.
func (s *shard) horizon() uint64 {
	return max(s.state.Newest, history) - history
}

// at returns the value of key as of ts.
func (s *shard) at(key string, ts uint64) ([]byte, bool) {
	for _, v := range slices.Backward(s.state.Versions[key]) {
		if v.Commit <= ts {
			return v.Value, !v.Deleted
		}
	}
	return nil, false
}

// blocking returns a prepared write inside r that a reader at ts must wait for.
// A transaction that began later commits later, so its writes cannot be seen.
func (s *shard) blocking(r span, ts uint64) *lock {
	for _, txn := range slices.Sorted(maps.Keys(s.state.Prepared)) {
		p := s.state.Prepared[txn]
		if txn < ts && slices.ContainsFunc(p.Writes, func(w write) bool { return r.holds(w.Key) }) {
			return &lock{txn, p.Primary}
		}
	}
	return nil
}

func (s *shard) scan(r span, ts uint64) []bptree.Pair {
	var out []bptree.Pair
	for _, key := range slices.Sorted(maps.Keys(s.state.Versions)) {
		if r.holds(key) && s.owns(key) {
			if value, ok := s.at(key, ts); ok {
				out = append(out, bptree.Pair{Key: key, Value: value})
			}
		}
	}
	return out
}

// ANCHOR: prepare

// prepare is the first phase. It checks, and then holds, everything the
// transaction needs, so that committing it later cannot fail.
func (s *shard) prepare(p prepared) outcome {
	if !s.takes(p) {
		return outcome{Moved: true}
	}
	changed := func(key string) bool {
		versions := s.state.Versions[key]
		return len(versions) > 0 && versions[len(versions)-1].Commit > p.Start
	}
	for _, id := range slices.Sorted(maps.Keys(s.state.Prepared)) {
		other := s.state.Prepared[id]
		if id == p.Start {
			continue
		}
		for _, w := range p.Writes { // against their writes and their reads
			if slices.ContainsFunc(other.Writes, func(o write) bool { return o.Key == w.Key }) ||
				slices.ContainsFunc(other.Reads, func(r span) bool { return r.holds(w.Key) }) {
				return outcome{Conflict: &lock{id, other.Primary}}
			}
		}
		for _, w := range other.Writes { // our reads against their writes
			if slices.ContainsFunc(p.Reads, func(r span) bool { return r.holds(w.Key) }) {
				return outcome{Conflict: &lock{id, other.Primary}}
			}
		}
	}
	for _, w := range p.Writes {
		if changed(w.Key) {
			return outcome{} // the first committer wins
		}
	}
	for _, r := range p.Reads {
		for key := range s.state.Versions {
			if r.holds(key) && changed(key) {
				return outcome{}
			}
		}
	}
	if p.Start < s.horizon() || s.state.Aborted[p.Start] {
		return outcome{} // too old to check, or given up on
	}
	s.state.Prepared[p.Start] = p
	s.since[p.Start] = s.now()
	return outcome{OK: true}
}

// ANCHOR_END: prepare

// finish releases a prepared transaction, applying its writes if it committed.
func (s *shard) finish(txn, commit uint64) {
	delete(s.since, txn) // every path below ends what was prepared
	if commit == 0 {
		s.state.Aborted[txn] = true // even if it was never prepared here
		delete(s.state.Prepared, txn)
		return
	}
	p, ok := s.state.Prepared[txn]
	if !ok {
		return // already done
	}
	delete(s.state.Prepared, txn)
	s.state.Newest = max(s.state.Newest, commit)
	horizon := s.horizon()
	maps.DeleteFunc(s.state.Aborted, func(old uint64, _ bool) bool { return old < horizon })
	for _, w := range p.Writes {
		versions := append(s.state.Versions[w.Key], version{commit, w.Value, w.Delete})
		// Keep the newest version at or before the horizon, and all after it.
		for len(versions) > 1 && versions[1].Commit <= horizon {
			versions = versions[1:]
		}
		s.state.Versions[w.Key] = versions
	}
}

// expired marks a question about a transaction that this node has seen wait
// too long, counting from when it applied the prepare.
func (s *shard) expired(c command) command {
	c.Lapsed = false
	if p, ok := s.state.Prepared[c.Txn.Start]; ok && s.now()-s.since[p.Start] >= lockTTL {
		c.Lapsed, c.Txn.At = true, p.At
	}
	return c
}

// ANCHOR: decide

// decide runs the commands of the second phase. The decision is whatever the
// primary shard's log says first: commit succeeds only while the transaction is
// still prepared there, and aborting is removing it.
func (s *shard) decide(c command) outcome {
	txn := c.Txn.Start
	switch c.Op {
	case "commit": // at the primary: this is the commit point
		if _, ok := s.state.Prepared[txn]; ok {
			s.state.Committed[txn] = c.Commit
			s.finish(txn, c.Commit)
		}
		_, committed := s.state.Committed[txn]
		return outcome{OK: committed}
	case "resolve": // elsewhere, or an abort anywhere
		s.finish(txn, c.Commit)
		return outcome{OK: true}
	case "status": // at the primary, from someone blocked by txn
		if commit, ok := s.state.Committed[txn]; ok {
			return outcome{OK: true, Commit: commit}
		}
		if p, ok := s.state.Prepared[txn]; ok && !(c.Lapsed && c.Txn.At == p.At) {
			return outcome{OK: true, Pending: true}
		}
		s.finish(txn, 0) // its coordinator is too slow or gone
		return outcome{OK: true}
	case "forget": // every participant has applied the commit
		delete(s.state.Committed, txn)
		return outcome{OK: true}
	}
	return outcome{}
}

// ANCHOR_END: decide

// Apply implements group.Machine.
func (s *shard) Apply(index uint64, data []byte) (any, error) {
	s.applied = index
	if len(data) == 0 {
		return outcome{OK: true}, nil
	}
	var c command
	if err := decode(data, &c); err != nil {
		return nil, err
	}
	var result outcome
	switch c.Op {
	case "prepare":
		c.Txn.At = index
		result = s.prepare(c.Txn)
	case "freeze", "install", "release", "accept":
		result = s.reshape(c)
	default:
		result = s.decide(c)
	}
	if s.trace != nil {
		s.trace.applied(event{Kind: "apply", Group: s.name, Index: index, Command: c, Outcome: result, After: s.summary()})
	}
	return result, nil
}

func (s *shard) Applied() uint64           { return s.applied }
func (s *shard) Close() error              { return nil }
func (s *shard) Snapshot() ([]byte, error) { return encode(s.state) }

func (s *shard) Restore(index uint64, snapshot []byte) error {
	if index <= s.applied {
		return nil
	}
	state := emptyState() // gob leaves out what is empty, so start with that
	if err := decode(snapshot, &state); err != nil {
		return err
	}
	if !state.Placed {
		state.Placed, state.Owned = true, s.initial
	}
	s.state, s.applied = state, index
	s.since = map[uint64]time.Duration{}
	for txn := range state.Prepared { // how long each has waited is not known
		s.since[txn] = s.now()
	}
	return nil
}

func encode(value any) ([]byte, error) {
	var buffer bytes.Buffer
	err := gob.NewEncoder(&buffer).Encode(value)
	return buffer.Bytes(), err
}

func decode(data []byte, into any) error { return gob.NewDecoder(bytes.NewReader(data)).Decode(into) }
