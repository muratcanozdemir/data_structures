package hotstuff

import (
	"bytes"
	"encoding/gob"
	"path/filepath"
	"slices"

	"github.com/muratcanozdemir/data_structures/capstone/disk"
	"github.com/muratcanozdemir/data_structures/capstone/record"
)

// State is what a replica must not forget in a crash. Forgetting Voted would
// let it vote twice in one view, and Locked, vote against a committed block.
type State struct {
	View, Voted  uint64
	Locked, High QC
	Committed    Hash
	Proofs       []QC // the certificate that ended each epoch
	// Paths shows that each of those changes committed, to one who has not the
	// blocks before it.
	Paths []Path
}

// Storage keeps a replica's state and blocks. Save and Compact return once
// what they were given is durable. Load returns the last checkpoint given to
// Compact, if any, and every block kept, in any order.
type Storage interface {
	Load() (State, *Checkpoint, []Block, error)
	Save(State, []Block) error
	// Compact replaces all that is stored.
	Compact(State, Checkpoint, []Block) error
}

// MemoryStorage survives a node being recreated, but not the process. For tests.
type MemoryStorage struct {
	state      State
	checkpoint *Checkpoint
	blocks     []Block
}

// Load implements Storage.
func (m *MemoryStorage) Load() (State, *Checkpoint, []Block, error) {
	return m.state, m.checkpoint, slices.Clone(m.blocks), nil
}

// Save implements Storage.
func (m *MemoryStorage) Save(state State, blocks []Block) error {
	m.state, m.blocks = state, append(m.blocks, blocks...)
	return nil
}

// Compact implements Storage.
func (m *MemoryStorage) Compact(state State, checkpoint Checkpoint, blocks []Block) error {
	m.state, m.checkpoint, m.blocks = state, &checkpoint, slices.Clone(blocks)
	return nil
}

type saved struct {
	State      State
	Checkpoint *Checkpoint
	Blocks     []Block
}

// FileStorage keeps a record log in one directory.
type FileStorage struct {
	disk       disk.FS
	path       string
	log        *record.Log
	state      State
	checkpoint *Checkpoint
	blocks     []Block
}

// OpenFileStorage opens or creates storage in dir.
func OpenFileStorage(dir string) (*FileStorage, error) { return OpenFileStorageOn(disk.OS, dir) }

// OpenFileStorageOn is OpenFileStorage on a given disk.
func OpenFileStorageOn(d disk.FS, dir string) (*FileStorage, error) {
	if err := d.MkdirAll(dir); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "log")
	log, records, err := record.OpenOn(d, path)
	if err != nil {
		return nil, err
	}
	f := &FileStorage{disk: d, path: path, log: log}
	for _, payload := range records {
		var s saved
		if err := gob.NewDecoder(bytes.NewReader(payload)).Decode(&s); err != nil {
			log.Close()
			return nil, err
		}
		f.state, f.blocks = s.State, append(f.blocks, s.Blocks...)
		if s.Checkpoint != nil {
			f.checkpoint = s.Checkpoint
		}
	}
	return f, nil
}

// Load implements Storage. It is meant to be called once, after opening.
func (f *FileStorage) Load() (State, *Checkpoint, []Block, error) {
	checkpoint, blocks := f.checkpoint, f.blocks
	f.checkpoint, f.blocks = nil, nil
	return f.state, checkpoint, blocks, nil
}

// Save implements Storage.
func (f *FileStorage) Save(state State, blocks []Block) error {
	data, err := encode(saved{state, nil, blocks})
	if err != nil {
		return err
	}
	return f.log.Append(data)
}

// Compact implements Storage, atomically replacing the log with one record.
func (f *FileStorage) Compact(state State, checkpoint Checkpoint, blocks []Block) error {
	data, err := encode(saved{state, &checkpoint, blocks})
	if err != nil {
		return err
	}
	// The log is given up first: opening the new one replaces the file.
	f.log.Close()
	if err := record.WriteFileOn(f.disk, f.path, record.Encode(data)); err != nil {
		return err
	}
	log, _, err := record.OpenOn(f.disk, f.path)
	if err == nil {
		f.log = log
	}
	return err
}

func encode(s saved) ([]byte, error) {
	var buffer bytes.Buffer
	err := gob.NewEncoder(&buffer).Encode(s)
	return buffer.Bytes(), err
}

// Close closes the log file.
func (f *FileStorage) Close() error { return f.log.Close() }
