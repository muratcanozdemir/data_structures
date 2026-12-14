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
}

// Storage keeps a replica's state and blocks. Save returns once they are
// durable. Load returns every block saved, in the order saved.
type Storage interface {
	Load() (State, []Block, error)
	Save(State, []Block) error
}

// MemoryStorage survives a node being recreated, but not the process. For tests.
type MemoryStorage struct {
	state  State
	blocks []Block
}

// Load implements Storage.
func (m *MemoryStorage) Load() (State, []Block, error) {
	return m.state, slices.Clone(m.blocks), nil
}

// Save implements Storage.
func (m *MemoryStorage) Save(state State, blocks []Block) error {
	m.state, m.blocks = state, append(m.blocks, blocks...)
	return nil
}

type saved struct {
	State  State
	Blocks []Block
}

// FileStorage keeps a record log in one directory.
type FileStorage struct {
	log    *record.Log
	state  State
	blocks []Block
}

// OpenFileStorage opens or creates storage in dir.
func OpenFileStorage(dir string) (*FileStorage, error) { return OpenFileStorageOn(disk.OS, dir) }

// OpenFileStorageOn is OpenFileStorage on a given disk.
func OpenFileStorageOn(d disk.FS, dir string) (*FileStorage, error) {
	if err := d.MkdirAll(dir); err != nil {
		return nil, err
	}
	log, records, err := record.OpenOn(d, filepath.Join(dir, "log"))
	if err != nil {
		return nil, err
	}
	f := &FileStorage{log: log}
	for _, payload := range records {
		var s saved
		if err := gob.NewDecoder(bytes.NewReader(payload)).Decode(&s); err != nil {
			log.Close()
			return nil, err
		}
		f.state, f.blocks = s.State, append(f.blocks, s.Blocks...)
	}
	return f, nil
}

// Load implements Storage. It is meant to be called once, after opening.
func (f *FileStorage) Load() (State, []Block, error) {
	blocks := f.blocks
	f.blocks = nil
	return f.state, blocks, nil
}

// Save implements Storage.
func (f *FileStorage) Save(state State, blocks []Block) error {
	var buffer bytes.Buffer
	if err := gob.NewEncoder(&buffer).Encode(saved{state, blocks}); err != nil {
		return err
	}
	return f.log.Append(buffer.Bytes())
}

// Close closes the log file.
func (f *FileStorage) Close() error { return f.log.Close() }
