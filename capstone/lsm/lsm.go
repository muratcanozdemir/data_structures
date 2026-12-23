// Package lsm is a small log-structured merge tree: a persistent key-value
// store with atomic batches.
package lsm

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/muratcanozdemir/data_structures/capstone/disk"
	"github.com/muratcanozdemir/data_structures/capstone/gobs"
	"github.com/muratcanozdemir/data_structures/capstone/record"
)

// Op is one write: a put, or a deletion (tombstone).
type Op struct {
	Key    string
	Value  []byte
	Delete bool
}

// Options tune when data moves to disk. Zero values select the defaults.
type Options struct {
	MemtableBytes int     // flush once the in-memory table holds about this much
	MaxTables     int     // compact once there are more SSTables than this
	Disk          disk.FS // nil means the real one
}

type manifest struct {
	Tables []string // oldest first
	Next   int
}

// DB is safe for concurrent use.
type DB struct {
	mu       sync.Mutex
	dir      string
	options  Options
	log      *record.Log
	memtable map[string]Op
	size     int
	tables   []*table
	next     int
}

// Open opens or creates a store in dir, recovering any writes in its log.
func Open(dir string, options Options) (*DB, error) {
	if options.MemtableBytes == 0 {
		options.MemtableBytes = 4 << 20
	}
	if options.MaxTables == 0 {
		options.MaxTables = 4
	}
	options.Disk = disk.Or(options.Disk)
	if err := options.Disk.MkdirAll(dir); err != nil {
		return nil, err
	}
	db := &DB{dir: dir, options: options, memtable: map[string]Op{}, next: 1}
	var m manifest
	data, err := record.ReadSealedOn(options.Disk, db.path("MANIFEST"))
	if err == nil {
		err = json.Unmarshal(data, &m)
		db.next = m.Next
	} else if errors.Is(err, fs.ErrNotExist) {
		err = nil
	}
	if err != nil {
		return nil, err
	}
	if err := record.RemoveTemporaries(options.Disk, db.path("MANIFEST")); err != nil {
		return nil, err
	}
	// Without a manifest nothing says which tables are not wanted.
	if data != nil {
		if err := db.removeUnlisted(m.Tables); err != nil {
			return nil, err
		}
	}
	for _, name := range m.Tables {
		t, err := openTable(options.Disk, db.path(name), name)
		if err != nil {
			return nil, err
		}
		db.tables = append(db.tables, t)
	}
	log, records, err := record.OpenOn(options.Disk, db.path("wal.log"))
	if err != nil {
		return nil, err
	}
	db.log = log
	for _, payload := range records {
		var batch []Op
		if err := gobs.Decode(payload, &batch); err != nil {
			return nil, err
		}
		db.remember(batch)
	}
	return db, nil
}

// removeUnlisted removes the tables that the manifest does not name, and those
// half written: what a flush or compaction cut short by a crash left behind.
func (db *DB) removeUnlisted(listed []string) error {
	names, err := db.options.Disk.ReadDir(db.dir)
	if err != nil {
		return err
	}
	for _, name := range names {
		table := strings.HasSuffix(name, ".sst") || strings.Contains(name, ".sst.tmp-")
		if table && !slices.Contains(listed, name) {
			if err := db.options.Disk.Remove(db.path(name)); err != nil {
				return err
			}
		}
	}
	return nil
}

// Write applies a batch atomically: after a crash all of it is there or none.
func (db *DB) Write(batch ...Op) error {
	db.mu.Lock()
	defer db.mu.Unlock()
	buffer, err := gobs.Encode(batch)
	if err != nil {
		return err
	}
	if err := db.log.Append(buffer); err != nil {
		return err
	}
	db.remember(batch)
	if db.size >= db.options.MemtableBytes {
		return db.flush()
	}
	return nil
}

// Get returns the value of key and whether it exists.
func (db *DB) Get(key string) ([]byte, bool, error) {
	db.mu.Lock()
	defer db.mu.Unlock()
	if op, ok := db.memtable[key]; ok {
		return bytes.Clone(op.Value), !op.Delete, nil
	}
	for _, t := range slices.Backward(db.tables) { // newest first
		op, ok, err := t.get(key)
		if err != nil || ok {
			return op.Value, ok && !op.Delete, err
		}
	}
	return nil, false, nil
}

// Dump returns every live key and value.
func (db *DB) Dump() (map[string][]byte, error) {
	db.mu.Lock()
	defer db.mu.Unlock()
	merged, err := db.merged()
	if err != nil {
		return nil, err
	}
	out := map[string][]byte{}
	for key, op := range merged {
		if !op.Delete {
			out[key] = bytes.Clone(op.Value)
		}
	}
	return out, nil
}

// Replace atomically swaps the whole content of the store for data.
func (db *DB) Replace(data map[string][]byte) error {
	db.mu.Lock()
	defer db.mu.Unlock()
	// Empty the log first, so that old writes cannot be replayed over data.
	if err := db.flush(); err != nil {
		return err
	}
	entries := make([]Op, 0, len(data))
	for key, value := range data {
		entries = append(entries, Op{Key: key, Value: value})
	}
	return db.swapTables(entries)
}

// Flush writes the in-memory table out as an SSTable.
func (db *DB) Flush() error {
	db.mu.Lock()
	defer db.mu.Unlock()
	return db.flush()
}

// Close releases the open files.
func (db *DB) Close() error {
	db.mu.Lock()
	defer db.mu.Unlock()
	errs := []error{db.log.Close()}
	for _, t := range db.tables {
		errs = append(errs, t.file.Close())
	}
	return errors.Join(errs...)
}

func (db *DB) path(name string) string { return filepath.Join(db.dir, name) }

func (db *DB) remember(batch []Op) {
	for _, op := range batch {
		db.memtable[op.Key] = op
		db.size += len(op.Key) + len(op.Value) + 16
	}
}

func (db *DB) flush() (err error) {
	defer flushes.Time()(&err)
	if len(db.memtable) == 0 {
		return nil
	}
	entries := make([]Op, 0, len(db.memtable))
	for _, op := range db.memtable {
		entries = append(entries, op)
	}
	t, err := db.newTable(entries)
	if err != nil {
		return err
	}
	tables := append(db.tables[:len(db.tables):len(db.tables)], t)
	if err := db.saveManifest(tables); err != nil {
		return err
	}
	db.tables = tables
	// A crash before this only replays writes that the table already holds.
	if err := db.log.Reset(); err != nil {
		return err
	}
	db.memtable, db.size = map[string]Op{}, 0
	if len(db.tables) > db.options.MaxTables {
		return db.compact()
	}
	return nil
}

// compact merges every SSTable, dropping overwritten values and tombstones.
func (db *DB) compact() (err error) {
	defer compactions.Time()(&err)
	merged, err := db.merged()
	if err != nil {
		return err
	}
	var live []Op
	for _, op := range merged {
		if !op.Delete {
			live = append(live, op)
		}
	}
	return db.swapTables(live)
}

func (db *DB) merged() (map[string]Op, error) {
	merged := map[string]Op{}
	for _, t := range db.tables { // later tables win
		entries, err := t.read(0, t.dataEnd)
		if err != nil {
			return nil, err
		}
		for _, op := range entries {
			merged[op.Key] = op
		}
	}
	maps.Copy(merged, db.memtable)
	return merged, nil
}

// swapTables replaces all SSTables with one holding entries.
func (db *DB) swapTables(entries []Op) error {
	t, err := db.newTable(entries)
	if err != nil {
		return err
	}
	if err := db.saveManifest([]*table{t}); err != nil {
		return err
	}
	old := db.tables
	db.tables = []*table{t}
	for _, t := range old {
		if err := errors.Join(t.file.Close(), db.options.Disk.Remove(db.path(t.name))); err != nil {
			return err
		}
	}
	return nil
}

func (db *DB) newTable(entries []Op) (*table, error) {
	name := fmt.Sprintf("%06d.sst", db.next)
	db.next++
	if err := writeTable(db.options.Disk, db.path(name), entries); err != nil {
		return nil, err
	}
	return openTable(db.options.Disk, db.path(name), name)
}

func (db *DB) saveManifest(tables []*table) error {
	m := manifest{Next: db.next}
	for _, t := range tables {
		m.Tables = append(m.Tables, t.name)
	}
	data, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return record.WriteSealedOn(db.options.Disk, db.path("MANIFEST"), data)
}
