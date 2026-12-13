// Package pagedb is a transactional key-value store on pages: a buffer pool, a
// B+ tree that grows and shrinks, a write-ahead log, and recovery after a crash
// in the style of ARIES (Mohan and others, 1992).
package pagedb

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"
)

// Limits on what can be stored, chosen so that a full node fits in a page.
const (
	MaxKey   = 64
	MaxValue = 192
	maxOrder = 15
	// A change to the tree pins at most this many pages, with some to spare.
	minFrames = 8
)

var (
	// ErrConflict means another transaction has written the key and has not
	// finished. Nothing waits, so nothing can deadlock.
	ErrConflict = errors.New("pagedb: key is held by another transaction")
	// ErrDone means the transaction has already committed or aborted.
	ErrDone = errors.New("pagedb: transaction is finished")
)

// Options tune a store. Zero values select the defaults.
type Options struct {
	Frames int // pages held in memory; default 64
	Order  int // most keys in a node, fixed when the store is created; default 15
}

// DB is safe for concurrent use.
type DB struct {
	mu      sync.Mutex
	files   []File
	master  File
	log     *wal
	pool    *pool
	active  map[uint64]*Txn
	locks   map[string]uint64 // key -> the unfinished transaction that wrote it
	nextTxn uint64
	stats   Stats
	broken  error // after a failure, memory can no longer be trusted
}

// Open opens or creates a store on disk, recovering it if need be.
func Open(disk Disk, options Options) (*DB, error) {
	if options.Frames == 0 {
		options.Frames = 64
	}
	if options.Order == 0 {
		options.Order = maxOrder
	}
	if options.Frames < minFrames || options.Order < 3 || options.Order > maxOrder {
		return nil, fmt.Errorf("pagedb: need at least %d frames and an order from 3 to %d", minFrames, maxOrder)
	}
	db := &DB{active: map[uint64]*Txn{}, locks: map[string]uint64{}, nextTxn: 1}
	if err := db.open(disk, options); err != nil {
		db.closeFiles()
		return nil, err
	}
	return db, nil
}

func (db *DB) open(disk Disk, options Options) error {
	for _, name := range []string{"pages", "journal", "log", "master"} {
		file, err := disk.Open(name)
		if err != nil {
			return err
		}
		db.files = append(db.files, file)
	}
	db.master = db.files[3]
	var records []logged
	log, err := openWAL(db.files[2], func(at lsn, r *logRecord) { records = append(records, logged{at, r}) })
	if err != nil {
		return err
	}
	db.log = log
	db.pool = &pool{file: db.files[0], journal: db.files[1], log: log,
		frames: map[uint32]*frame{}, capacity: options.Frames}
	repaired, err := db.pool.repair()
	if err != nil {
		return err
	}
	if repaired {
		db.stats.Repaired++
	}
	if len(records) == 0 {
		return db.create(options.Order)
	}
	checkpoint, err := readMaster(db.master)
	if err != nil {
		return err
	}
	return db.recover(records, checkpoint)
}

// create writes the meta page and an empty root.
func (db *DB) create(order int) error {
	c := &change{db: db}
	defer c.release()
	meta, err := c.get(0)
	if err != nil {
		return err
	}
	root, err := c.get(1)
	if err != nil {
		return err
	}
	*meta.page = page{Kind: pageMeta, Root: 1, Count: 2, Order: order}
	*root.page = page{Kind: pageLeaf}
	if err := c.commit(meta, root); err != nil {
		return err
	}
	return db.log.flush(meta.page.LSN)
}

// Recovery says what opening the store had to do.
func (db *DB) Recovery() Stats { return db.stats }

// fail stops the store: it must be opened again, and recovered.
func (db *DB) fail(err error) error {
	if err != nil && db.broken == nil {
		db.broken = err
	}
	return err
}

// Checkpoint notes in the log what is unfinished and what is not yet on disk,
// so that recovery can start here. It writes no pages.
func (db *DB) Checkpoint() error {
	db.mu.Lock()
	defer db.mu.Unlock()
	return db.checkpoint()
}

func (db *DB) checkpoint() error {
	if db.broken != nil {
		return db.broken
	}
	r := &logRecord{Type: recCheckpoint, Dirty: db.pool.dirty(), NextTxn: db.nextTxn}
	for _, id := range slices.Sorted(maps.Keys(db.active)) {
		t := db.active[id]
		if t.last != 0 {
			r.Txns = append(r.Txns, txnEntry{id, t.last, t.undoNext})
		}
	}
	at, err := db.log.append(r)
	if err == nil {
		err = db.log.flush(at)
	}
	if err == nil {
		err = writeMaster(db.master, at)
	}
	return db.fail(err)
}

// Close writes everything out. Transactions still running are rolled back when
// the store is next opened.
func (db *DB) Close() error {
	db.mu.Lock()
	defer db.mu.Unlock()
	var err error
	for _, d := range db.pool.dirty() {
		if err == nil && db.broken == nil {
			err = db.fail(db.pool.write(db.pool.frames[d.Page]))
		}
	}
	if err == nil {
		err = db.checkpoint()
	}
	db.broken = errors.New("pagedb: closed")
	return errors.Join(err, db.closeFiles())
}

func (db *DB) closeFiles() error {
	var errs []error
	for _, f := range db.files {
		errs = append(errs, f.Close())
	}
	return errors.Join(errs...)
}

// Txn is a transaction. Its writes are seen by others only once it commits;
// its reads see the latest committed values, which may change between reads.
type Txn struct {
	db             *DB
	id             uint64
	last, undoNext lsn
	keys           []string // those it holds
	done           bool
}

// Begin starts a transaction.
func (db *DB) Begin() *Txn {
	db.mu.Lock()
	defer db.mu.Unlock()
	t := &Txn{db: db, id: db.nextTxn}
	db.nextTxn++
	db.active[t.id] = t
	return t
}

func (t *Txn) usable() error {
	if t.done {
		return ErrDone
	}
	return t.db.broken
}

func (t *Txn) lock(key string) error {
	holder, held := t.db.locks[key]
	if held && holder != t.id {
		return ErrConflict
	}
	if !held {
		t.db.locks[key] = t.id
		t.keys = append(t.keys, key)
	}
	return nil
}

// apply logs a change to one key and makes it.
func (t *Txn) apply(r *logRecord) error {
	locate := t.db.makeSpare
	if r.HasNew {
		locate = t.db.makeRoom
	}
	f, err := locate(r.Key)
	if err != nil {
		return err
	}
	defer f.release()
	r.Txn, r.Prev, r.Page = t.id, t.last, f.id
	r.Old, r.HadOld = f.page.lookup(r.Key)
	at, err := t.db.log.append(r)
	if err != nil {
		return err
	}
	f.page.set(r.Key, r.New, r.HasNew)
	f.changed(at)
	t.last, t.undoNext = at, at
	if r.Type == recCompensate {
		t.undoNext = r.UndoNext
	}
	return nil
}

func (t *Txn) write(key string, value []byte, present bool) error {
	t.db.mu.Lock()
	defer t.db.mu.Unlock()
	if err := t.usable(); err != nil {
		return err
	}
	if len(key) > MaxKey || len(value) > MaxValue {
		return fmt.Errorf("pagedb: keys are at most %d bytes and values %d", MaxKey, MaxValue)
	}
	if err := t.lock(key); err != nil {
		return err
	}
	if !present { // removing an absent key changes nothing
		f, err := t.db.leaf(key)
		if err != nil {
			return t.db.fail(err)
		}
		_, found := f.page.lookup(key)
		f.release()
		if !found {
			return nil
		}
	}
	return t.db.fail(t.apply(&logRecord{Type: recUpdate, Key: key, New: value, HasNew: present}))
}

// Put gives key a value.
func (t *Txn) Put(key string, value []byte) error { return t.write(key, value, true) }

// Delete removes key.
func (t *Txn) Delete(key string) error { return t.write(key, nil, false) }

// Get returns the value of key.
func (t *Txn) Get(key string) ([]byte, bool, error) {
	t.db.mu.Lock()
	defer t.db.mu.Unlock()
	if err := t.usable(); err != nil {
		return nil, false, err
	}
	if holder, held := t.db.locks[key]; held && holder != t.id {
		return nil, false, ErrConflict
	}
	f, err := t.db.leaf(key)
	if err != nil {
		return nil, false, t.db.fail(err)
	}
	defer f.release()
	value, found := f.page.lookup(key)
	return slices.Clone(value), found, nil
}

// Scan calls visit for each pair with from <= key < to, in order. visit must
// not use the store.
func (t *Txn) Scan(from, to string, visit func(key string, value []byte)) error {
	t.db.mu.Lock()
	defer t.db.mu.Unlock()
	if err := t.usable(); err != nil {
		return err
	}
	for key, holder := range t.db.locks {
		if holder != t.id && key >= from && key < to {
			return ErrConflict
		}
	}
	meta, err := t.db.pool.get(0)
	if err != nil {
		return t.db.fail(err)
	}
	root := meta.page.Root
	meta.release()
	return t.db.fail(t.db.walk(root, from, to, visit))
}

func (t *Txn) finish() {
	t.done = true
	delete(t.db.active, t.id)
	for _, key := range t.keys {
		delete(t.db.locks, key)
	}
}

// Commit makes the transaction's writes permanent. If it fails, they may or may
// not survive: opening the store again settles it.
func (t *Txn) Commit() error {
	t.db.mu.Lock()
	defer t.db.mu.Unlock()
	if err := t.usable(); err != nil {
		return err
	}
	if t.last != 0 {
		at, err := t.db.log.append(&logRecord{Type: recCommit, Txn: t.id, Prev: t.last})
		if err == nil {
			err = t.db.log.flush(at)
		}
		if err != nil {
			return t.db.fail(err)
		}
	}
	t.finish()
	return nil
}

// Abort takes back the transaction's writes.
func (t *Txn) Abort() error {
	t.db.mu.Lock()
	defer t.db.mu.Unlock()
	if err := t.usable(); err != nil {
		return err
	}
	if t.last != 0 {
		for t.undoNext != 0 {
			if _, err := t.undo(); err != nil {
				return t.db.fail(err)
			}
		}
		if _, err := t.db.log.append(&logRecord{Type: recEnd, Txn: t.id, Prev: t.last}); err != nil {
			return t.db.fail(err)
		}
	}
	t.finish()
	return nil
}
