// Package sqldb is a small SQL database with multi-version concurrency control.
//
// Committed writes go to a write-ahead log and a skip list of versions. A
// checkpoint merges them with the previous B+ tree into a new one and empties
// the log. A transaction reads the database as it was when it began.
package sqldb

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"

	"github.com/muratcanozdemir/data_structures/capstone/bptree"
	"github.com/muratcanozdemir/data_structures/capstone/disk"
	"github.com/muratcanozdemir/data_structures/capstone/gobs"
	"github.com/muratcanozdemir/data_structures/capstone/record"
	"github.com/muratcanozdemir/data_structures/capstone/skiplist"
)

// ErrConflict means another transaction committed first. Run this one again.
var ErrConflict = errors.New("conflicting concurrent transaction")

var errDone = errors.New("transaction already finished")

// checkpointAfter is how many keys may collect in memory before a checkpoint.
const checkpointAfter = 10_000

// version is the value of a key as of a commit; nil Value means deleted.
type version struct {
	commit uint64
	value  []byte
}

type write struct {
	Key    string
	Value  []byte
	Delete bool // gob cannot tell a nil value from an empty one
}

type commitRecord struct {
	Commit uint64
	Writes []write
}

// DB is safe for concurrent use. Each Txn is not.
type DB struct {
	lock   *os.File // held for as long as the database is open; nil off the real disk
	disk   disk.FS
	mu     sync.Mutex
	dir    string
	log    *record.Log
	tree   *bptree.Tree // nil before the first checkpoint
	recent *skiplist.List[[]version]
	last   uint64 // newest commit
	active int
}

// ErrLocked means another process has the database open.
var ErrLocked = errors.New("database is in use")

// lockDir takes an advisory lock that the system drops if the process dies.
func lockDir(dir string) (*os.File, error) {
	file, err := os.OpenFile(filepath.Join(dir, "LOCK"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		file.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			err = ErrLocked
		}
		return nil, fmt.Errorf("%s: %w", dir, err)
	}
	return file, nil
}

// Open opens or creates a database in dir.
func Open(dir string) (*DB, error) { return OpenOn(disk.OS, dir) }

// OpenOn is Open on a given disk. Only on the real one is another process kept
// out.
func OpenOn(d disk.FS, dir string) (_ *DB, err error) {
	if err := d.MkdirAll(dir); err != nil {
		return nil, err
	}
	var lock *os.File
	if d == disk.OS {
		if lock, err = lockDir(dir); err != nil {
			return nil, err
		}
	}
	defer func() {
		if err != nil {
			lock.Close()
		}
	}()
	db := &DB{lock: lock, disk: d, dir: dir, recent: skiplist.New[[]version]()}
	if err := record.RemoveTemporaries(d, filepath.Join(dir, "CURRENT")); err != nil {
		return nil, err
	}
	name, err := record.ReadSealedOn(d, filepath.Join(dir, "CURRENT"))
	if err == nil {
		if db.tree, err = bptree.OpenOn(d, filepath.Join(dir, filepath.Base(string(name)))); err != nil {
			return nil, err
		}
		db.last = db.tree.Meta()
		// Only CURRENT says which trees are not wanted.
		if err := removeOtherTrees(d, dir, filepath.Base(string(name))); err != nil {
			db.tree.Close()
			return nil, err
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	log, records, err := record.OpenOn(d, filepath.Join(dir, "wal"))
	if err != nil {
		return nil, err
	}
	db.log = log
	for _, payload := range records {
		var c commitRecord
		if err := gobs.Decode(payload, &c); err != nil {
			return nil, err
		}
		if c.Commit > db.last { // older ones are already in the tree
			db.remember(c)
		}
	}
	return db, nil
}

// removeOtherTrees removes what a checkpoint cut short by a crash left behind:
// trees that are not current, and ones half written.
func removeOtherTrees(d disk.FS, dir, current string) error {
	names, err := d.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, name := range names {
		if strings.HasPrefix(name, "tree-") && name != current {
			if err := d.Remove(filepath.Join(dir, name)); err != nil {
				return err
			}
		}
	}
	return nil
}

// Close closes the files.
func (db *DB) Close() error {
	db.mu.Lock()
	defer db.mu.Unlock()
	err := db.log.Close()
	if db.lock != nil {
		err = errors.Join(err, db.lock.Close())
	}
	if db.tree != nil {
		err = errors.Join(err, db.tree.Close())
	}
	return err
}

// Txn is a transaction: it sees a snapshot, plus its own writes.
type Txn struct {
	db           *DB
	start        uint64
	writes       map[string][]byte
	reads        [][2]string // key ranges, tracked when serializable
	serializable bool
	done         bool
}

// Begin starts a transaction. With snapshot isolation (serializable false) two
// transactions conflict only if they write the same key. Serializable also
// fails one whose reads were changed by another before it committed.
func (db *DB) Begin(serializable bool) *Txn {
	db.mu.Lock()
	defer db.mu.Unlock()
	db.active++
	return &Txn{db: db, start: db.last, writes: map[string][]byte{}, serializable: serializable}
}

// visible returns the newest version no later than at.
func visible(versions []version, at uint64) (version, bool) {
	for _, v := range slices.Backward(versions) {
		if v.commit <= at {
			return v, true
		}
	}
	return version{}, false
}

// Get returns the value of key, or nil if there is none.
func (t *Txn) Get(key string) ([]byte, error) {
	if t.done {
		return nil, errDone
	}
	if value, ok := t.writes[key]; ok {
		return value, nil
	}
	t.track(key, key+"\x00")
	t.db.mu.Lock()
	defer t.db.mu.Unlock()
	if versions, ok := t.db.recent.Get(key); ok {
		if v, ok := visible(versions, t.start); ok {
			return v.value, nil
		}
	}
	if t.db.tree == nil {
		return nil, nil
	}
	value, _, err := t.db.tree.Get(key)
	return value, err
}

// Scan returns the pairs with from <= key < to, in key order.
func (t *Txn) Scan(from, to string) ([]bptree.Pair, error) {
	if t.done {
		return nil, errDone
	}
	t.track(from, to)
	found := map[string][]byte{}
	t.db.mu.Lock()
	if t.db.tree != nil {
		if err := t.db.tree.Scan(from, to, func(p bptree.Pair) { found[p.Key] = p.Value }); err != nil {
			t.db.mu.Unlock()
			return nil, err
		}
	}
	t.db.recent.Ascend(from, func(key string, versions []version) bool {
		if key >= to {
			return false
		}
		if v, ok := visible(versions, t.start); ok {
			found[key] = v.value
		}
		return true
	})
	t.db.mu.Unlock()
	for key, value := range t.writes {
		if key >= from && key < to {
			found[key] = value
		}
	}
	var out []bptree.Pair
	for _, key := range slices.Sorted(maps.Keys(found)) {
		if found[key] != nil {
			out = append(out, bptree.Pair{Key: key, Value: found[key]})
		}
	}
	return out, nil
}

func (t *Txn) track(from, to string) {
	if t.serializable {
		t.reads = append(t.reads, [2]string{from, to})
	}
}

// Watch makes Commit fail if key changes before it, at either isolation level.
func (t *Txn) Watch(key string) {
	if !t.serializable && !t.done {
		t.reads = append(t.reads, [2]string{key, key + "\x00"})
	}
}

// Serialize makes the rest of the transaction serializable.
func (t *Txn) Serialize() { t.serializable = true }

// Set stores a value; it takes effect for others on Commit.
func (t *Txn) Set(key string, value []byte) { t.writes[key] = append([]byte{}, value...) }

// Delete removes a key.
func (t *Txn) Delete(key string) { t.writes[key] = nil }

// Rollback abandons the transaction. It does nothing after Commit.
func (t *Txn) Rollback() {
	if !t.done {
		t.db.mu.Lock()
		defer t.db.mu.Unlock()
		t.finish()
	}
}

func (t *Txn) finish() {
	t.done = true
	t.db.active--
}

// ANCHOR: commit

// Commit makes the writes durable and visible, or returns ErrConflict.
func (t *Txn) Commit() (err error) {
	defer commits.Time()(&err)
	if t.done {
		return errDone
	}
	db := t.db
	db.mu.Lock()
	defer db.mu.Unlock()
	defer t.finish()
	if len(t.writes) == 0 {
		return nil // a read-only snapshot is already consistent
	}
	changed := func(key string) bool {
		versions, ok := db.recent.Get(key)
		return ok && versions[len(versions)-1].commit > t.start
	}
	for key := range t.writes {
		if changed(key) {
			return ErrConflict // the first committer wins
		}
	}
	conflict := false
	for _, r := range t.reads {
		db.recent.Ascend(r[0], func(key string, _ []version) bool {
			conflict = conflict || (key < r[1] && changed(key))
			return key < r[1] && !conflict
		})
	}
	if conflict {
		return ErrConflict
	}
	c := commitRecord{Commit: db.last + 1}
	for key, value := range t.writes {
		c.Writes = append(c.Writes, write{key, value, value == nil})
	}
	buffer, err := gobs.Encode(c)
	if err != nil {
		return err
	}
	if err := db.log.Append(buffer); err != nil {
		return err
	}
	db.remember(c)
	// Old versions can be dropped only when nobody else might still read them.
	if db.active == 1 && db.recent.Len() >= checkpointAfter {
		// The commit is already durable, so a failed checkpoint must not report
		// it as failed. A damaged log makes the next commit fail instead.
		_ = db.checkpoint()
	}
	return nil
}

// ANCHOR_END: commit

func (db *DB) remember(c commitRecord) {
	for _, w := range c.Writes {
		var value []byte
		if !w.Delete {
			value = append([]byte{}, w.Value...)
		}
		versions, _ := db.recent.Get(w.Key)
		db.recent.Set(w.Key, append(versions, version{c.Commit, value}))
	}
	db.last = c.Commit
}

// Checkpoint folds the log into a new B+ tree. It needs a quiet moment: it
// returns ErrConflict while transactions are open.
func (db *DB) Checkpoint() error {
	db.mu.Lock()
	defer db.mu.Unlock()
	if db.active > 0 {
		return ErrConflict
	}
	return db.checkpoint()
}

func (db *DB) checkpoint() error {
	all := map[string][]byte{}
	if db.tree != nil {
		if err := db.tree.All(func(p bptree.Pair) { all[p.Key] = p.Value }); err != nil {
			return err
		}
	}
	db.recent.Ascend("", func(key string, versions []version) bool {
		all[key] = versions[len(versions)-1].value
		return true
	})
	var pairs []bptree.Pair
	for _, key := range slices.Sorted(maps.Keys(all)) {
		if all[key] != nil {
			pairs = append(pairs, bptree.Pair{Key: key, Value: all[key]})
		}
	}
	name := "tree-" + strconv.FormatUint(db.last, 10)
	if err := bptree.WriteOn(db.disk, filepath.Join(db.dir, name), pairs, db.last); err != nil {
		return err
	}
	tree, err := bptree.OpenOn(db.disk, filepath.Join(db.dir, name))
	if err != nil {
		return err
	}
	if err := record.WriteSealedOn(db.disk, filepath.Join(db.dir, "CURRENT"), []byte(name)); err != nil {
		tree.Close()
		return err
	}
	if old := db.tree; old != nil {
		old.Close()
		if previous := "tree-" + strconv.FormatUint(old.Meta(), 10); previous != name {
			db.disk.Remove(filepath.Join(db.dir, previous))
		}
	}
	db.tree, db.recent = tree, skiplist.New[[]version]()
	return db.log.Reset()
}
