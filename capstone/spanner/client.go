package spanner

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/gobs"
	"github.com/muratcanozdemir/data_structures/capstone/group"
	"github.com/muratcanozdemir/data_structures/capstone/ring"
)

// ErrAborted means the transaction did not commit and left nothing: an older
// transaction wounded it, or it waited too long. Update starts it again.
var ErrAborted = errors.New("spanner: transaction aborted")

// ErrUnknown means the transaction may have committed: its coordinator lost
// contact before it knew, or before it had finished. Nothing is left undone for
// good, since whoever next meets the transaction's locks finishes it as its
// coordinator group decided.
var ErrUnknown = errors.New("spanner: commit outcome unknown")

// Options tune a DB. Zero values select the defaults.
type Options struct {
	// LockTimeout is how long to wait for a lock before dealing with whoever
	// holds it. Default 200ms.
	LockTimeout time.Duration
	// Poll is how often to look again at something being waited for. Default 2ms.
	Poll time.Duration
	// NoCommitWait skips commit wait. It exists to show what commit wait is
	// for; with it, a transaction can be reported as committed while a clock
	// somewhere still says that its timestamp is in the future.
	NoCommitWait bool
}

// DB is a client of a set of groups. It is the coordinator of the transactions
// it runs, and holds nothing that a restart would lose: a transaction whose
// coordinator disappears is finished by whoever is blocked by it. Each client
// has its own clock, as each machine does.
type DB struct {
	hosts  []*group.Host
	groups []string
	ring   ring.Ring
	tt     TrueTime
	opts   Options
	hint   sync.Map // group -> index in hosts of the last host that led it
	salt   uint64
	seq    atomic.Uint64

	// afterDecide, in tests, is called between the decision to commit and the
	// writes being applied; an error from it stands in for the coordinator
	// dying there.
	afterDecide func() error
	// beforeDecide is the same, between preparing and deciding.
	beforeDecide func() error
}

// Open returns a client of the groups, which every host in hosts holds a
// replica of. The keys are divided among the groups by consistent hashing.
func Open(hosts []*group.Host, groups []string, tt TrueTime, opts Options) *DB {
	if opts.LockTimeout == 0 {
		opts.LockTimeout = 200 * time.Millisecond
	}
	if opts.Poll == 0 {
		opts.Poll = 2 * time.Millisecond
	}
	return &DB{hosts: hosts, groups: groups, ring: ring.New(groups, 32), tt: tt, opts: opts, salt: rand.Uint64()}
}

func (db *DB) shard(key string) string { return db.ring.Shard(key) }

func (db *DB) sleep(ctx context.Context, d time.Duration) error {
	select {
	case <-time.After(d):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// exec replicates a command in a group, trying each host for its leader. Every
// command is idempotent, so one whose outcome was unknown is simply sent again.
func (db *DB) exec(ctx context.Context, g string, c Command) (Reply, error) {
	data, err := gobs.Encode(c)
	if err != nil {
		return Reply{}, err
	}
	start, _ := db.hint.Load(g)
	first, _ := start.(int)
	for {
		for i := range db.hosts {
			n := (first + i) % len(db.hosts)
			attempt, cancel := context.WithTimeout(ctx, 3*time.Second)
			out, err := db.hosts[n].Execute(attempt, g, data)
			cancel()
			if err == nil {
				if r, ok := out.(Reply); ok {
					db.hint.Store(g, n)
					return r, nil
				}
			}
			if ctx.Err() != nil {
				return Reply{}, ctx.Err()
			}
		}
		if err := db.sleep(ctx, 5*time.Millisecond); err != nil {
			return Reply{}, err
		}
	}
}

// Txn is a read-write transaction. It reads under locks and keeps its writes
// to itself until Commit. It is not safe for concurrent use.
type Txn struct {
	db      *DB
	ctx     context.Context
	id      TxnID
	touched map[string]bool // groups where it holds a lock or has written
	writes  map[string]Write
	seen    map[string]Write // what it read, so that it is read once
}

// Begin starts a read-write transaction. Most callers want Update, which also
// starts it again when it is aborted.
func (db *DB) Begin(ctx context.Context) *Txn { return db.begin(ctx, db.tt.Now().Latest) }

func (db *DB) begin(ctx context.Context, prio int64) *Txn {
	return &Txn{db: db, ctx: ctx, id: TxnID{prio, db.salt + db.seq.Add(1)}, touched: map[string]bool{},
		writes: map[string]Write{}, seen: map[string]Write{}}
}

// call sends a command, and while the answer is that the transaction must wait,
// waits and sends it again. If the wait runs long it deals with the holder: a
// transaction that is not prepared is wounded whatever its age, since it is
// either too slow or dead, and one that is prepared is finished according to
// what its coordinator decided.
func (db *DB) call(ctx context.Context, g string, c Command) (Reply, error) {
	var since time.Time
	for {
		r, err := db.exec(ctx, g, c)
		if err != nil || r.Outcome != Wait {
			return r, err
		}
		if since.IsZero() {
			since = time.Now()
		}
		if time.Since(since) > db.opts.LockTimeout {
			if err := db.deal(ctx, g, r); err != nil {
				return r, err
			}
			since = time.Now()
		}
		if err := db.sleep(ctx, db.opts.Poll); err != nil {
			return r, err
		}
	}
}

// deal gets a holder out of the way of someone who has waited long enough.
func (db *DB) deal(ctx context.Context, g string, w Reply) error {
	if w.HolderState == Active {
		_, err := db.exec(ctx, g, Command{Op: "wound", Txn: w.Holder})
		return err
	}
	return db.resolve(ctx, g, w.Holder, w.HolderCoord)
}

// resolve finishes a transaction that is prepared in group g, or decided, by
// asking its coordinator group what happened. If the coordinator never decided
// to commit, it now decides to abort, and the coordinator that is slow, not
// dead, finds that its commit is refused.
func (db *DB) resolve(ctx context.Context, g string, id TxnID, coord string) error {
	d, err := db.exec(ctx, coord, Command{Op: "decide", Txn: id})
	if err != nil {
		return err
	}
	if !d.Commit {
		resolved.Inc("abort")
		_, err = db.exec(ctx, g, Command{Op: "apply", Txn: id})
		return err
	}
	resolved.Inc("commit")
	if err := db.tt.WaitAfter(ctx, d.Ts); err != nil { // the owner would have waited too
		return err
	}
	return db.each(append(slices.Clone(d.Parts), g), func(p string) error {
		_, err := db.exec(ctx, p, Command{Op: "apply", Txn: id, Ok: true, Ts: d.Ts})
		return err
	})
}

// each runs fn for every group at once and returns the first error.
func (db *DB) each(groups []string, fn func(string) error) error {
	groups = slices.Compact(slices.Sorted(slices.Values(groups)))
	errs := make([]error, len(groups))
	var wg sync.WaitGroup
	for i, g := range groups {
		wg.Go(func() { errs[i] = fn(g) })
	}
	wg.Wait()
	for _, err := range errs {
		if errors.Is(err, ErrAborted) {
			return err
		}
	}
	return errors.Join(errs...)
}

func aborted(r Reply) bool { return r.Outcome == Gone || r.Outcome == Refused }

// Get returns the value of key, taking a shared lock on it. A key read twice,
// or written by this transaction, is not read again.
func (t *Txn) Get(key string) ([]byte, bool, error) {
	if w, ok := t.writes[key]; ok {
		return w.Value, !w.Delete, nil
	}
	if w, ok := t.seen[key]; ok {
		return w.Value, !w.Delete, nil
	}
	g := t.db.shard(key)
	t.touched[g] = true
	r, err := t.db.call(t.ctx, g, Command{Op: "read", Txn: t.id, Key: key})
	if err != nil {
		return nil, false, err
	}
	if aborted(r) {
		return nil, false, ErrAborted
	}
	t.seen[key] = Write{Key: key, Value: r.Value, Delete: !r.Found}
	return r.Value, r.Found, nil
}

// Set buffers a write.
func (t *Txn) Set(key string, value []byte) {
	t.writes[key] = Write{Key: key, Value: slices.Clone(value)}
}

// Delete buffers a deletion.
func (t *Txn) Delete(key string) { t.writes[key] = Write{Key: key, Delete: true} }

// Rollback gives up the transaction and lets go of its locks.
func (t *Txn) Rollback() {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(t.ctx), 3*time.Second)
	defer cancel()
	t.db.each(slices.Collect(maps.Keys(t.touched)), func(g string) error {
		_, err := t.db.exec(ctx, g, Command{Op: "apply", Txn: t.id})
		return err
	})
}

// Commit makes the writes happen, all or none, and returns the timestamp they
// happened at. If it fails with ErrAborted, nothing was written.
//
//  1. Each group that was read or written takes part. Those written get the
//     writes, take their locks and hold them.
//  2. Each of those but one, the coordinator, prepares: it promises to commit
//     and says the timestamp it prepared at.
//  3. The coordinator records the decision to commit, with a timestamp above
//     all of those and above the clock's latest reading.
//  4. Commit wait: nothing more happens until that timestamp has certainly
//     passed.
//  5. Every group applies the writes at the timestamp and lets go of the locks.
func (t *Txn) Commit() (int64, error) {
	ts, err := t.commit()
	if err != nil {
		if errors.Is(err, ErrAborted) {
			txns.Inc("aborted")
		} else {
			txns.Inc("failed")
		}
		if !errors.Is(err, ErrUnknown) {
			t.Rollback()
		}
		return 0, err
	}
	txns.Inc("committed")
	return ts, nil
}

// ANCHOR: commit
func (t *Txn) commit() (int64, error) {
	db, ctx := t.db, t.ctx
	// Every group where it holds a lock takes part, written or not: a read
	// there is good only if the lock is still held when the commit is decided.
	byGroup := map[string][]Write{}
	for _, w := range t.writes {
		g := db.shard(w.Key)
		byGroup[g] = append(byGroup[g], w)
		t.touched[g] = true
	}
	parts := slices.Sorted(maps.Keys(t.touched))
	acquire := func(g, coord string) error {
		r, err := db.call(ctx, g, Command{Op: "acquire", Txn: t.id, Writes: byGroup[g], Coord: coord})
		if err == nil && aborted(r) {
			err = ErrAborted
		}
		return err
	}
	if len(byGroup) == 0 { // it only read
		// If every group still holds its locks, all were held at once, and
		// what was read holds together.
		if err := db.each(parts, func(g string) error { return acquire(g, "") }); err != nil {
			return 0, err
		}
		t.Rollback()
		return 0, nil
	}
	coord := slices.Sorted(maps.Keys(byGroup))[0]
	if err := db.each(parts, func(g string) error { return acquire(g, coord) }); err != nil {
		return 0, err
	}
	var mu sync.Mutex
	var highest int64
	others := slices.DeleteFunc(slices.Clone(parts), func(g string) bool { return g == coord })
	err := db.each(others, func(g string) error {
		r, err := db.exec(ctx, g, Command{Op: "prepare", Txn: t.id, Floor: db.tt.Now().Latest})
		if err == nil && aborted(r) {
			err = ErrAborted
		}
		mu.Lock()
		highest = max(highest, r.Ts)
		mu.Unlock()
		return err
	})
	if err != nil {
		return 0, err
	}
	if db.beforeDecide != nil {
		if err := db.beforeDecide(); err != nil {
			return 0, fmt.Errorf("%w: %w", ErrUnknown, err)
		}
	}
	decided := time.Now()
	r, err := db.exec(ctx, coord, Command{Op: "commit", Txn: t.id, Floor: db.tt.Now().Latest, MaxTs: highest, Parts: parts})
	if err != nil { // the decision may have been made
		return 0, fmt.Errorf("%w: %w", ErrUnknown, err)
	}
	if aborted(r) {
		return 0, ErrAborted
	}
	ts := r.Ts
	if db.afterDecide != nil {
		if err := db.afterDecide(); err != nil {
			return ts, fmt.Errorf("%w: %w", ErrUnknown, err)
		}
	}
	if !db.opts.NoCommitWait {
		if err := db.tt.WaitAfter(ctx, ts); err != nil {
			return ts, fmt.Errorf("%w: %w", ErrUnknown, err)
		}
	}
	commitWait.Since(decided)
	err = db.each(parts, func(g string) error {
		_, err := db.exec(ctx, g, Command{Op: "apply", Txn: t.id, Ok: true, Ts: ts})
		return err
	})
	if err != nil {
		return ts, fmt.Errorf("%w: %w", ErrUnknown, err)
	}
	return ts, nil
}

// ANCHOR_END: commit
// Update runs fn in a read-write transaction and commits it, again and again,
// at the same rank, for as long as it is aborted. fn must be safe to repeat.
// It returns the commit timestamp.
func (db *DB) Update(ctx context.Context, fn func(*Txn) error) (int64, error) {
	prio := db.tt.Now().Latest
	for attempt := 0; ; attempt++ {
		t := db.begin(ctx, prio)
		err := fn(t)
		if err == nil {
			var ts int64
			if ts, err = t.Commit(); err == nil {
				return ts, nil
			}
		} else {
			t.Rollback()
		}
		if !errors.Is(err, ErrAborted) {
			return 0, err
		}
		if err := db.sleep(ctx, time.Duration(rand.IntN(1+min(attempt, 8)*3))*time.Millisecond); err != nil {
			return 0, err
		}
	}
}

// Snapshot reads the database as it was at one timestamp. It takes no locks
// and writes nothing, and can be answered by any replica.
type Snapshot struct {
	db  *DB
	ctx context.Context
	ts  int64
}

// ReadOnly begins a read of the database as of now: at the latest time the
// clock says it could be, so that it sees everything that had finished before.
func (db *DB) ReadOnly(ctx context.Context) *Snapshot {
	return &Snapshot{db, ctx, db.tt.Now().Latest}
}

// At begins a read of the database as it was at ts, a timestamp from the past.
func (db *DB) At(ctx context.Context, ts int64) *Snapshot { return &Snapshot{db, ctx, ts} }

// Ts is the timestamp being read at.
func (s *Snapshot) Ts() int64 { return s.ts }

// Get returns the value of key at the snapshot's timestamp. A replica that has
// not yet seen all that happened up to then is waited for, or is told to move
// on, and a replica that knows of a transaction that may commit before then
// waits for it.
func (s *Snapshot) Get(key string) ([]byte, bool, error) {
	db, g := s.db, s.db.shard(key)
	var since time.Time
	for try := rand.IntN(len(db.hosts)); ; try++ {
		var res ReadResult
		h := db.hosts[try%len(db.hosts)]
		if !h.Read(g, func(m group.Machine) { res = m.(*Machine).ReadAt(key, s.ts) }) {
			if err := db.sleep(s.ctx, db.opts.Poll); err != nil {
				return nil, false, err
			}
			continue
		}
		reads.Inc(fmt.Sprint(res.Ready))
		if res.Ready {
			return res.Value, res.Found, nil
		}
		if since.IsZero() {
			since = time.Now()
		}
		switch {
		case res.Blocked && time.Since(since) > db.opts.LockTimeout:
			if err := db.resolve(s.ctx, g, res.Blocker, res.BlockerCoord); err != nil {
				return nil, false, err
			}
			since = time.Now()
		case !res.Blocked:
			// Nothing is pending: the group has only given out earlier
			// timestamps, and promises, with a log entry, to give no more.
			if _, err := db.exec(s.ctx, g, Command{Op: "advance", Floor: s.ts}); err != nil {
				return nil, false, err
			}
		}
		if err := db.sleep(s.ctx, db.opts.Poll); err != nil {
			return nil, false, err
		}
	}
}
