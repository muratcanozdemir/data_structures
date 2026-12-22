package spanner

import (
	"bytes"
	"cmp"
	"fmt"
	"maps"
	"slices"

	"github.com/muratcanozdemir/data_structures/capstone/gobs"
)

// TxnID names a transaction, and gives it a rank. Of two transactions the one
// with the lower Prio is older and wins a conflict (see wound-wait in the book);
// N tells apart those that began at the same instant, and attempts of one
// transaction that were wounded and began again at its old rank.
type TxnID struct {
	Prio int64
	N    uint64
}

func (a TxnID) older(b TxnID) bool {
	return cmp.Or(cmp.Compare(a.Prio, b.Prio), cmp.Compare(a.N, b.N)) < 0
}

func compareTxn(a, b TxnID) int { return cmp.Or(cmp.Compare(a.Prio, b.Prio), cmp.Compare(a.N, b.N)) }

// State is where a transaction is, as one group knows it.
type State int

const (
	// Active: it holds locks, or may ask for them, and may be wounded.
	Active State = iota
	// Prepared: this group has promised to commit it if asked, so it holds its
	// locks come what may, and nobody may wound it.
	Prepared
	// Committed: in the coordinator group, the decision is made and recorded. The
	// writes are applied later, after commit wait.
	Committed
	// Applied: it is over, and its writes, if any, are in the versions.
	Applied
	// Aborted: it is over, and left nothing.
	Aborted
)

func (s State) String() string {
	return [...]string{"active", "prepared", "committed", "applied", "aborted"}[s]
}

// Write is one change: a value for a key, or a deletion.
type Write struct {
	Key    string
	Value  []byte
	Delete bool
}

type version struct {
	Ts      int64
	Value   []byte
	Deleted bool
}

type lockState struct {
	Shared  map[TxnID]bool
	Excl    TxnID
	HasExcl bool
}

type txnRec struct {
	ID        TxnID
	State     State
	Acquired  bool // it has the locks for its writes
	PrepareTs int64
	CommitTs  int64
	Writes    []Write
	Coord     string   // the group that decides
	Parts     []string // the groups taking part, known where the decision is made
	Held      []string // keys it holds locks on
}

// Machine is the state of one group: the versions of each key, the locks that
// transactions hold, and what is known of each transaction. It is a
// deterministic function of the commands it is given, so every replica of the
// group holds the same. A replica that is not the leader may answer reads of
// the past from it, with ReadAt.
type Machine struct {
	versions map[string][]version
	locks    map[string]*lockState
	txns     map[TxnID]*txnRec
	pending  map[TxnID]int64 // timestamps below which a prepared transaction may still commit
	lastTs   int64           // no timestamp at or below this will be given again
}

// NewMachine returns an empty group state, to be given to group.Host.Add.
func NewMachine() *Machine {
	return &Machine{versions: map[string][]version{}, locks: map[string]*lockState{}, txns: map[TxnID]*txnRec{}, pending: map[TxnID]int64{}}
}

// Command is what is replicated.
type Command struct {
	Op     string // read, acquire, prepare, commit, apply, wound, decide or advance
	Txn    TxnID
	Key    string
	Writes []Write
	Coord  string
	Floor  int64    // the latest the clock could say: timestamps given are above it
	Parts  []string // commit: the groups taking part
	MaxTs  int64    // commit: the highest timestamp a participant prepared at
	Ok     bool     // apply: commit if true, else abort
	Ts     int64    // apply: the commit timestamp
}

// Outcome says how a command went.
type Outcome int

const (
	// Done: it happened.
	Done Outcome = iota
	// Wait: a transaction that may not be wounded holds what is wanted.
	Wait
	// Gone: the transaction is aborted here.
	Gone
	// Refused: a decision was already made the other way.
	Refused
)

// Reply is the answer to a Command.
type Reply struct {
	Outcome Outcome
	Value   []byte // read
	Found   bool   // read
	Ts      int64  // prepare: the timestamp; commit and decide: the commit timestamp
	Commit  bool   // decide: the outcome
	Parts   []string
	// For Wait: who is in the way, and what is needed to settle with them.
	Holder      TxnID
	HolderState State
	HolderCoord string
}

// Apply implements group.Machine.
func (m *Machine) Apply(_ uint64, command []byte) (any, error) {
	if len(command) == 0 {
		return nil, nil
	}
	var c Command
	if err := gobs.Decode(command, &c); err != nil {
		return nil, fmt.Errorf("spanner: bad command: %w", err)
	}
	switch c.Op {
	case "read":
		return m.read(c), nil
	case "acquire":
		return m.acquire(c), nil
	case "prepare":
		return m.prepare(c), nil
	case "commit":
		return m.commit(c), nil
	case "apply":
		return m.apply(c), nil
	case "wound":
		return m.wound(c), nil
	case "decide":
		return m.decide(c), nil
	case "advance":
		m.lastTs = max(m.lastTs, c.Floor)
		return Reply{}, nil
	}
	return nil, fmt.Errorf("spanner: unknown command %q", c.Op)
}

func (m *Machine) rec(id TxnID) *txnRec {
	r := m.txns[id]
	if r == nil {
		r = &txnRec{ID: id}
		m.txns[id] = r
	}
	return r
}

// release lets go of everything the transaction holds.
func (m *Machine) release(r *txnRec) {
	for _, key := range r.Held {
		l := m.locks[key]
		if l == nil {
			continue
		}
		delete(l.Shared, r.ID)
		if l.HasExcl && l.Excl == r.ID {
			l.HasExcl = false
		}
		if len(l.Shared) == 0 && !l.HasExcl {
			delete(m.locks, key)
		}
	}
	r.Held = nil
	delete(m.pending, r.ID)
}

func (m *Machine) abort(r *txnRec) {
	m.release(r)
	r.State, r.Writes = Aborted, nil
}

// ANCHOR: contend
// contend asks for a lock. Transactions in the way that are younger and may
// still be wounded are wounded; if any other is in the way, the answer is to
// wait for it. Nothing is granted unless all are out of the way.
func (m *Machine) contend(r *txnRec, key string, exclusive bool) *Reply {
	l := m.locks[key]
	if l == nil {
		l = &lockState{Shared: map[TxnID]bool{}}
		m.locks[key] = l
	}
	var holders []TxnID
	if l.HasExcl && l.Excl != r.ID {
		holders = append(holders, l.Excl)
	}
	if exclusive {
		for h := range l.Shared {
			if h != r.ID {
				holders = append(holders, h)
			}
		}
	}
	slices.SortFunc(holders, compareTxn)
	var wait *txnRec
	for _, h := range holders {
		hr := m.txns[h]
		if r.ID.older(h) && hr.State == Active {
			m.abort(hr)
			wounded.Inc()
		} else if wait == nil {
			wait = hr
		}
	}
	if wait != nil {
		if l = m.locks[key]; l != nil && len(l.Shared) == 0 && !l.HasExcl {
			delete(m.locks, key)
		}
		return &Reply{Outcome: Wait, Holder: wait.ID, HolderState: wait.State, HolderCoord: wait.Coord}
	}
	if l = m.locks[key]; l == nil { // wounding the last holder let go of it
		l = &lockState{Shared: map[TxnID]bool{}}
		m.locks[key] = l
	}
	if exclusive {
		l.Excl, l.HasExcl = r.ID, true
	} else if !(l.HasExcl && l.Excl == r.ID) {
		l.Shared[r.ID] = true
	}
	if !slices.Contains(r.Held, key) {
		r.Held = append(r.Held, key)
	}
	return nil
}

// ANCHOR_END: contend
func (m *Machine) latest(key string) (value []byte, found bool) {
	vs := m.versions[key]
	if len(vs) == 0 || vs[len(vs)-1].Deleted {
		return nil, false
	}
	return vs[len(vs)-1].Value, true
}

// read takes a shared lock and returns the newest value.
func (m *Machine) read(c Command) Reply {
	r := m.rec(c.Txn)
	if r.State != Active {
		return Reply{Outcome: Gone}
	}
	if w := m.contend(r, c.Key, false); w != nil {
		return *w
	}
	v, ok := m.latest(c.Key)
	return Reply{Value: bytes.Clone(v), Found: ok}
}

// acquire takes the exclusive locks that the writes need, and keeps the writes.
func (m *Machine) acquire(c Command) Reply {
	r := m.rec(c.Txn)
	if r.State != Active {
		return Reply{Outcome: Gone}
	}
	for _, w := range c.Writes {
		if wait := m.contend(r, w.Key, true); wait != nil {
			return *wait
		}
	}
	r.Writes, r.Coord, r.Acquired = c.Writes, c.Coord, true
	return Reply{}
}

// prepare promises to commit. The timestamp it returns is above everything this
// group has given out before, so that a read at an earlier timestamp that has
// been answered is not changed by this transaction.
func (m *Machine) prepare(c Command) Reply {
	r := m.rec(c.Txn)
	switch {
	case r.State == Aborted:
		return Reply{Outcome: Gone}
	case r.State != Active:
		return Reply{Ts: r.PrepareTs}
	case !r.Acquired:
		m.abort(r)
		return Reply{Outcome: Gone}
	}
	r.PrepareTs = max(c.Floor, m.lastTs+1)
	m.lastTs = r.PrepareTs
	r.State = Prepared
	m.pending[r.ID] = r.PrepareTs
	return Reply{Ts: r.PrepareTs}
}

// ANCHOR: decide
// commit records the decision to commit, in the group that decides. The
// timestamp is above the clock's latest reading, above everything that every
// participant prepared at, and above everything this group has given out. The
// first keeps it after the moment the commit was asked for, and so, with commit
// wait, after any transaction that finished before.
func (m *Machine) commit(c Command) Reply {
	r := m.rec(c.Txn)
	switch r.State {
	case Aborted:
		return Reply{Outcome: Gone}
	case Committed, Applied:
		return Reply{Ts: r.CommitTs, Parts: r.Parts}
	case Prepared:
		return Reply{Outcome: Refused}
	}
	if !r.Acquired {
		m.abort(r)
		return Reply{Outcome: Gone}
	}
	s := max(c.Floor, c.MaxTs, m.lastTs+1)
	m.lastTs = s
	r.State, r.CommitTs, r.PrepareTs, r.Parts = Committed, s, s, c.Parts
	m.pending[r.ID] = s
	return Reply{Ts: s, Parts: c.Parts}
}

// ANCHOR_END: decide
// apply finishes a transaction: it writes its versions at the commit timestamp,
// or throws them away, and lets go of its locks.
func (m *Machine) apply(c Command) Reply {
	r := m.rec(c.Txn)
	switch {
	case c.Ok && r.State == Aborted, !c.Ok && (r.State == Committed || r.State == Applied):
		return Reply{Outcome: Refused}
	case r.State == Applied, r.State == Aborted:
		return Reply{}
	case !c.Ok:
		m.abort(r)
		return Reply{}
	}
	for _, w := range r.Writes {
		m.versions[w.Key] = append(m.versions[w.Key], version{Ts: c.Ts, Value: w.Value, Deleted: w.Delete})
		slices.SortStableFunc(m.versions[w.Key], func(a, b version) int { return cmp.Compare(a.Ts, b.Ts) })
	}
	m.lastTs = max(m.lastTs, c.Ts)
	m.release(r)
	r.State, r.CommitTs, r.Writes = Applied, c.Ts, nil
	return Reply{}
}

// wound aborts a transaction that is not prepared. A transaction that is
// unknown here is made so that it is already aborted, and a late request of its
// own finds the door shut.
func (m *Machine) wound(c Command) Reply {
	r := m.rec(c.Txn)
	switch r.State {
	case Active:
		m.abort(r)
		wounded.Inc()
		return Reply{}
	case Aborted:
		return Reply{}
	}
	return Reply{Outcome: Refused}
}

// decide settles a transaction that nobody is finishing. If the decision to
// commit was not recorded, it is now a decision to abort, and a commit that
// arrives later is refused. The answer is final either way.
func (m *Machine) decide(c Command) Reply {
	r := m.rec(c.Txn)
	switch r.State {
	case Committed, Applied:
		return Reply{Commit: true, Ts: r.CommitTs, Parts: r.Parts}
	case Aborted:
		return Reply{}
	}
	m.abort(r)
	return Reply{}
}

// ReadResult is what a read of the past found.
type ReadResult struct {
	// Ready is false until this replica knows everything that happens at or
	// below the timestamp: Value means nothing then.
	Ready bool
	Value []byte
	Found bool
	// Blocker is the transaction that is holding the read up, if one is: it is
	// prepared, and may commit at or below the timestamp.
	Blocker      TxnID
	Blocked      bool
	BlockerCoord string
}

// safe is the timestamp up to which this group will give no more, and so up to
// which its versions are complete: below that of each prepared transaction, and
// no later than the last timestamp given.
func (m *Machine) safe() int64 {
	s := m.lastTs
	for _, p := range m.pending {
		s = min(s, p-1)
	}
	return s
}

// ANCHOR: readat
// ReadAt reads the newest version of key at or below ts, with no lock and no
// log entry, on any replica. It is not ready until the replica's safe time has
// reached ts: no transaction can still commit at or below it that this replica
// does not know of.
func (m *Machine) ReadAt(key string, ts int64) ReadResult {
	if m.safe() < ts {
		var res ReadResult
		for id, p := range m.pending {
			if p <= ts && (!res.Blocked || compareTxn(id, res.Blocker) < 0) {
				res.Blocker, res.Blocked, res.BlockerCoord = id, true, m.txns[id].Coord
			}
		}
		return res
	}
	vs := m.versions[key]
	i := len(vs)
	for i > 0 && vs[i-1].Ts > ts {
		i--
	}
	if i == 0 || vs[i-1].Deleted {
		return ReadResult{Ready: true}
	}
	return ReadResult{Ready: true, Value: bytes.Clone(vs[i-1].Value), Found: true}
}

// ANCHOR_END: readat
// LastTs is the last timestamp given, for tests.
func (m *Machine) LastTs() int64 { return m.lastTs }

type snapshot struct {
	Versions map[string][]version
	Locks    map[string]*lockState
	Txns     map[TxnID]*txnRec
	LastTs   int64
}

// Applied implements group.Machine. The state is in memory, so it is rebuilt
// from the snapshot and the log.
func (m *Machine) Applied() uint64 { return 0 }

// Snapshot implements group.Machine.
func (m *Machine) Snapshot() ([]byte, error) {
	return gobs.Encode(snapshot{m.versions, m.locks, m.txns, m.lastTs})
}

// Restore implements group.Machine.
func (m *Machine) Restore(_ uint64, data []byte) error {
	var s snapshot
	if err := gobs.Decode(data, &s); err != nil {
		return err
	}
	*m = *NewMachine()
	if s.Versions != nil {
		m.versions = s.Versions
	}
	if s.Locks != nil {
		m.locks = s.Locks
	}
	if s.Txns != nil {
		m.txns = s.Txns
	}
	m.lastTs = s.LastTs
	for _, l := range m.locks {
		if l.Shared == nil { // gob leaves an empty map out
			l.Shared = map[TxnID]bool{}
		}
	}
	for id, r := range m.txns {
		if r.State == Prepared || r.State == Committed {
			m.pending[id] = r.PrepareTs
		}
	}
	return nil
}

// Close implements group.Machine.
func (m *Machine) Close() error { return nil }

// Keys returns the keys that have versions, for tests.
func (m *Machine) Keys() []string { return slices.Sorted(maps.Keys(m.versions)) }
