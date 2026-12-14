package raft

import (
	"bytes"
	"encoding/gob"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"

	"github.com/muratcanozdemir/data_structures/capstone/disk"
	"github.com/muratcanozdemir/data_structures/capstone/record"
)

// Storage keeps what a node must not forget in a crash. Every method returns
// only once the data is durable.
type Storage interface {
	Load() (HardState, Snapshot, []Entry, error)
	SetHardState(HardState) error
	// Append stores entries, replacing any from entries[0].Index onwards.
	Append(entries []Entry) error
	// SaveSnapshot stores the snapshot and keeps only suffix after it.
	SaveSnapshot(snapshot Snapshot, state HardState, suffix []Entry) error
}

// MemoryStorage survives a node being recreated, but not the process. For tests.
type MemoryStorage struct {
	state    HardState
	snapshot Snapshot
	entries  []Entry
}

func (m *MemoryStorage) Load() (HardState, Snapshot, []Entry, error) {
	return m.state, m.snapshot, slices.Clone(m.entries), nil
}

func (m *MemoryStorage) SetHardState(state HardState) error {
	m.state = state
	return nil
}

func (m *MemoryStorage) Append(entries []Entry) error {
	var err error
	m.entries, err = splice(m.entries, entries)
	return err
}

func (m *MemoryStorage) SaveSnapshot(snapshot Snapshot, state HardState, suffix []Entry) error {
	m.snapshot, m.state, m.entries = snapshot, state, slices.Clone(suffix)
	return nil
}

func splice(log, entries []Entry) ([]Entry, error) {
	if len(entries) == 0 {
		return log, nil
	}
	first := entries[0].Index
	if len(log) == 0 || first <= log[0].Index {
		return slices.Clone(entries), nil
	}
	keep := first - log[0].Index
	if keep > uint64(len(log)) {
		return nil, fmt.Errorf("gap in log before index %d", first)
	}
	return append(log[:keep:keep], entries...), nil
}

// logRecord is one line of the on-disk log: a new hard state, or entries.
type logRecord struct {
	State   *HardState
	Entries []Entry
}

// FileStorage keeps a record log and a snapshot file in one directory.
type FileStorage struct {
	disk disk.FS
	dir  string
	log  *record.Log
}

// OpenFileStorage opens or creates storage in dir.
func OpenFileStorage(dir string) (*FileStorage, error) { return OpenFileStorageOn(disk.OS, dir) }

// OpenFileStorageOn is OpenFileStorage on a given disk.
func OpenFileStorageOn(d disk.FS, dir string) (*FileStorage, error) {
	if err := d.MkdirAll(dir); err != nil {
		return nil, err
	}
	log, _, err := record.OpenOn(d, filepath.Join(dir, "log"))
	if err != nil {
		return nil, err
	}
	return &FileStorage{disk: d, dir: dir, log: log}, nil
}

func (f *FileStorage) Load() (state HardState, snapshot Snapshot, entries []Entry, err error) {
	data, err := record.ReadSealedOn(f.disk, filepath.Join(f.dir, "snapshot"))
	if err == nil {
		err = decode(data, &snapshot)
	} else if errors.Is(err, fs.ErrNotExist) {
		err = nil
	}
	if err != nil {
		return
	}
	// Opening replaces the file, so the log in hand must be given up for it.
	if err = f.log.Close(); err != nil {
		return
	}
	log, records, err := record.OpenOn(f.disk, filepath.Join(f.dir, "log"))
	if err != nil {
		return
	}
	f.log = log
	// A new variable, so that what was read can be compared with what is kept.
	var read []Entry
	for _, payload := range records {
		var r logRecord
		if err = decode(payload, &r); err != nil {
			return
		}
		if r.State != nil {
			state = *r.State
		}
		if read, err = splice(read, r.Entries); err != nil {
			return
		}
	}
	if entries, err = afterSnapshot(read, snapshot); err != nil {
		return
	}
	// Entries dropped here must leave the file too, or those appended next
	// would follow them: after a gap, or a term that gets them dropped as well.
	if len(entries) != len(read) {
		err = f.rewrite(state, entries)
	}
	return
}

// afterSnapshot drops what the snapshot covers. A crash can leave the log
// behind the snapshot, in which case none of it can be trusted.
func afterSnapshot(entries []Entry, snapshot Snapshot) ([]Entry, error) {
	if len(entries) == 0 {
		return nil, nil
	}
	first, last := entries[0].Index, entries[len(entries)-1].Index
	switch {
	case first > snapshot.Index+1:
		return nil, fmt.Errorf("log starts at %d, after snapshot %d", first, snapshot.Index)
	case first == snapshot.Index+1:
		return entries, nil
	case last < snapshot.Index || entries[snapshot.Index-first].Term != snapshot.Term:
		return nil, nil
	}
	return entries[snapshot.Index-first+1:], nil
}

func (f *FileStorage) SetHardState(state HardState) error {
	return f.append(logRecord{State: &state})
}

func (f *FileStorage) Append(entries []Entry) error {
	return f.append(logRecord{Entries: entries})
}

func (f *FileStorage) append(r logRecord) error {
	data, err := encode(r)
	if err != nil {
		return err
	}
	return f.log.Append(data)
}

func (f *FileStorage) SaveSnapshot(snapshot Snapshot, state HardState, suffix []Entry) error {
	data, err := encode(snapshot)
	if err != nil {
		return err
	}
	if err := record.WriteSealedOn(f.disk, filepath.Join(f.dir, "snapshot"), data); err != nil {
		return err
	}
	return f.rewrite(state, suffix)
}

// rewrite atomically replaces the log with one holding state and entries.
func (f *FileStorage) rewrite(state HardState, entries []Entry) error {
	rest, err := encode(logRecord{State: &state, Entries: entries})
	if err != nil {
		return err
	}
	path := filepath.Join(f.dir, "log")
	if err := record.WriteFileOn(f.disk, path, record.Encode(rest)); err != nil {
		return err
	}
	f.log.Close()
	return f.reopen(path)
}

// reopen replaces the log with the one at path, keeping the old one if that
// cannot be opened, so that there is always one to close.
func (f *FileStorage) reopen(path string) error {
	log, _, err := record.OpenOn(f.disk, path)
	if err == nil {
		f.log = log
	}
	return err
}

// Close closes the log file.
func (f *FileStorage) Close() error { return f.log.Close() }

func encode(value any) ([]byte, error) {
	var buffer bytes.Buffer
	err := gob.NewEncoder(&buffer).Encode(value)
	return buffer.Bytes(), err
}

func decode(data []byte, into any) error {
	return gob.NewDecoder(bytes.NewReader(data)).Decode(into)
}
