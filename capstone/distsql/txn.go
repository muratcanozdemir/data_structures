package distsql

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/bptree"
	"github.com/muratcanozdemir/data_structures/capstone/sqldb"
)

var (
	// ErrConflict means the transaction was not committed. Run it again.
	ErrConflict = errors.New("conflicting concurrent transaction")
	// ErrUnknown means the reply to the commit was lost: it may have happened.
	ErrUnknown = errors.New("commit outcome unknown")
)

const retries = 5 // of a read that finds a lock

// Txn is a transaction coordinated by one node. It reads the cluster as it was
// at its start, and keeps its writes to itself until Commit. It implements
// sqldb.Store. It is not safe for concurrent use.
type Txn struct {
	server       *Server
	ctx          context.Context
	start        uint64
	writes       map[string]write
	seen         map[string][]byte // a snapshot cannot change, so read once
	reads        []span
	serializable bool
}

var _ sqldb.Store = (*Txn)(nil)

// Begin starts a transaction.
func (s *Server) Begin(ctx context.Context, serializable bool) (*Txn, error) {
	start, err := s.timestamp(ctx)
	if err != nil {
		return nil, err
	}
	return &Txn{server: s, ctx: ctx, start: start, writes: map[string]write{}, seen: map[string][]byte{}, serializable: serializable}, nil
}

// read repeats a request until no undecided transaction is in its way. It
// returns with Moved set if the map the request went by is out of date.
func (t *Txn) read(name string, in request) (response, error) {
	in.At = t.start
	for range retries {
		out, err := t.server.call(t.ctx, name, in)
		switch {
		case err != nil: // whatever happened to a read, nothing was committed
			return out, fmt.Errorf("%w: %v", errUnreached, err)
		case out.Moved:
			return out, nil
		case out.TooOld:
			return out, ErrConflict
		case out.Blocked == nil:
			return out, nil
		}
		if !t.server.settle(t.ctx, name, *out.Blocked) {
			if err := t.wait(); err != nil {
				return out, err
			}
		}
	}
	return response{}, ErrConflict
}

// wait gives whatever is in the way a moment to finish.
func (t *Txn) wait() error {
	select {
	case <-time.After(20 * time.Millisecond):
		return nil
	case <-t.ctx.Done():
		return t.ctx.Err()
	}
}

// routed runs a read against the map, and again with a newer one if a shard
// says that it has moved on. Reading a snapshot twice does no harm.
func (t *Txn) routed(read func(shardMap) (moved bool, err error)) error {
	for range retries {
		moved, err := read(t.server.placement())
		if err != nil || !moved {
			return err
		}
		t.server.refresh(t.ctx)
		if err := t.wait(); err != nil { // the move may not be finished
			return err
		}
	}
	return ErrConflict
}

func (t *Txn) track(from, to string) {
	if t.serializable {
		t.reads = append(t.reads, span{from, to})
	}
}

// Watch implements sqldb.Store.
func (t *Txn) Watch(key string) {
	if !t.serializable {
		t.reads = append(t.reads, span{key, key + "\x00"})
	}
}

// Serialize implements sqldb.Store.
func (t *Txn) Serialize() { t.serializable = true }

// Set implements sqldb.Store.
func (t *Txn) Set(key string, value []byte) {
	t.writes[key] = write{Key: key, Value: append([]byte{}, value...)}
}

// Delete implements sqldb.Store.
func (t *Txn) Delete(key string) { t.writes[key] = write{Key: key, Delete: true} }

// Get implements sqldb.Store.
func (t *Txn) Get(key string) ([]byte, error) {
	if w, ok := t.writes[key]; ok {
		return w.Value, nil
	}
	t.track(key, key+"\x00")
	if value, ok := t.seen[key]; ok {
		return value, nil
	}
	var out response
	err := t.routed(func(m shardMap) (moved bool, err error) {
		out, err = t.read(m.owner(key), request{Op: "get", Key: key})
		return out.Moved, err
	})
	if err != nil {
		return nil, err
	}
	var value []byte // nil if there is none
	if out.Found {
		value = append([]byte{}, out.Value...)
	}
	t.seen[key] = value
	return value, nil
}

// Scan implements sqldb.Store. Hashing scatters a range, so every shard that
// serves any keys is asked.
func (t *Txn) Scan(from, to string) ([]bptree.Pair, error) {
	t.track(from, to)
	var found map[string][]byte
	err := t.routed(func(m shardMap) (bool, error) {
		found = map[string][]byte{}
		for _, name := range m.serving() {
			out, err := t.read(name, request{Op: "scan", Range: span{from, to}, Epoch: m.Epoch})
			if err != nil || out.Moved {
				return out.Moved, err
			}
			for _, p := range out.Pairs {
				found[p.Key] = append([]byte{}, p.Value...)
				t.seen[p.Key] = found[p.Key]
			}
		}
		return false, nil
	})
	if err != nil {
		return nil, err
	}
	for key, w := range t.writes {
		switch {
		case key < from || key >= to:
		case w.Delete:
			delete(found, key)
		default:
			found[key] = w.Value
		}
	}
	pairs := make([]bptree.Pair, 0, len(found))
	for _, key := range slices.Sorted(maps.Keys(found)) {
		pairs = append(pairs, bptree.Pair{Key: key, Value: found[key]})
	}
	return pairs, nil
}

// participants groups what must be prepared by shard.
func (t *Txn) participants() map[string]*prepared {
	m := t.server.placement()
	out := map[string]*prepared{}
	of := func(name string) *prepared {
		if out[name] == nil {
			out[name] = &prepared{Start: t.start, Epoch: m.Epoch}
		}
		return out[name]
	}
	for _, key := range slices.Sorted(maps.Keys(t.writes)) {
		p := of(m.owner(key))
		p.Writes = append(p.Writes, t.writes[key])
	}
	for _, r := range t.reads {
		names := m.serving()
		if r.single() { // one key lives on one shard
			names = []string{m.owner(r.From)}
		}
		for _, name := range names {
			of(name).Reads = append(of(name).Reads, r)
		}
	}
	return out
}

// ANCHOR: commit

// Commit runs two-phase commit. The first shard with a write is the primary: it
// is prepared first, so that a lock anywhere else implies the primary knows of
// the transaction, and its log records the decision.
func (t *Txn) Commit() (err error) {
	defer commits.Time()(&err)
	if len(t.writes) == 0 {
		return nil // a snapshot is already consistent
	}
	s, parts := t.server, t.participants()
	names := slices.SortedFunc(maps.Keys(parts), func(a, b string) int {
		if wa, wb := len(parts[a].Writes) > 0, len(parts[b].Writes) > 0; wa != wb {
			if wa {
				return -1
			}
			return 1
		}
		return strings.Compare(a, b)
	})
	primary := names[0]
	txn := prepared{Start: t.start}
	abort := func() error {
		for _, name := range names { // if this fails, the locks expire
			s.write(t.ctx, name, command{Op: "resolve", Txn: txn})
		}
		return ErrConflict
	}

	moved := false
	for _, name := range names { // phase one
		p := *parts[name]
		p.Primary = primary
		result, err := s.write(t.ctx, name, command{Op: "prepare", Txn: p})
		if err == nil && result.Conflict != nil && s.settle(t.ctx, name, *result.Conflict) {
			result, err = s.write(t.ctx, name, command{Op: "prepare", Txn: p})
		}
		moved = moved || result.Moved
		if err != nil || !result.OK {
			if moved { // so that running it again has a chance
				s.refresh(t.ctx)
			}
			return abort()
		}
	}

	// The commit time is taken after every lock is in place, so a reader that
	// began later is certain to meet either the lock or the new version.
	commit, err := s.timestamp(t.ctx)
	if err != nil {
		return abort()
	}
	result, err := s.write(t.ctx, primary, command{Op: "commit", Txn: txn, Commit: commit})
	switch {
	case errors.Is(err, errUnreached):
		return abort()
	case err != nil:
		return ErrUnknown
	case !result.OK:
		return abort() // someone gave up on us and aborted
	}

	// Committed. Anyone who finds a lock left behind will finish the job.
	finished := true
	for _, name := range names[1:] {
		_, err := s.write(t.ctx, name, command{Op: "resolve", Txn: txn, Commit: commit})
		finished = finished && err == nil
	}
	if finished {
		s.write(t.ctx, primary, command{Op: "forget", Txn: txn})
	}
	return nil
}

// ANCHOR_END: commit
