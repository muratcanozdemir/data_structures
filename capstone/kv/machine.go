package kv

import (
	"bytes"
	"encoding/binary"
	"encoding/gob"

	"github.com/muratcanozdemir/data_structures/capstone/disk"
	"github.com/muratcanozdemir/data_structures/capstone/lsm"
)

// Operations a command can carry. Reads go through the log too, which makes
// them linearizable.
const (
	OpGet = iota + 1
	OpPut
	OpDelete
)

// Command is one client request, as stored in the Raft log. Client and Seq are
// optional: a write whose Seq is not newer than the client's last is skipped,
// so retries do not apply twice. A client must send one write at a time.
type Command struct {
	Op     int
	Key    string
	Value  []byte
	Client string
	Seq    uint64
}

// Result is the outcome of an applied command.
type Result struct {
	Value []byte
	Found bool
}

// Key prefixes inside the LSM tree.
const (
	dataPrefix    = "k/"
	sessionPrefix = "s/"
	appliedKey    = "m/applied"
)

// Machine is the state machine: an LSM tree that records, atomically with each
// write, how far through the Raft log it has got.
type Machine struct {
	db      *lsm.DB
	applied uint64
}

func openMachine(d disk.FS, dir string) (*Machine, error) {
	db, err := lsm.Open(dir, lsm.Options{Disk: d})
	if err != nil {
		return nil, err
	}
	m := &Machine{db: db}
	value, ok, err := db.Get(appliedKey)
	if ok {
		m.applied = binary.BigEndian.Uint64(value)
	}
	return m, err
}

// Apply executes the entry at index, unless it has been applied before.
func (m *Machine) Apply(index uint64, data []byte) (any, error) {
	var result Result
	if index <= m.applied {
		return result, nil
	}
	batch := []lsm.Op{{Key: appliedKey, Value: number(index)}}
	if len(data) > 0 { // empty for a new leader's no-op
		var c Command
		if err := gob.NewDecoder(bytes.NewReader(data)).Decode(&c); err != nil {
			return result, err
		}
		if c.Op == OpGet {
			value, found, err := m.db.Get(dataPrefix + c.Key)
			if err != nil {
				return result, err
			}
			result = Result{value, found}
		} else {
			repeat, err := m.seen(c)
			if err != nil {
				return result, err
			}
			if !repeat {
				batch = append(batch, lsm.Op{Key: dataPrefix + c.Key, Value: c.Value, Delete: c.Op == OpDelete})
				if c.Client != "" {
					batch = append(batch, lsm.Op{Key: sessionPrefix + c.Client, Value: number(c.Seq)})
				}
			}
		}
	}
	if err := m.db.Write(batch...); err != nil {
		return result, err
	}
	m.applied = index
	return result, nil
}

func (m *Machine) seen(c Command) (bool, error) {
	if c.Client == "" {
		return false, nil
	}
	value, ok, err := m.db.Get(sessionPrefix + c.Client)
	return ok && c.Seq <= binary.BigEndian.Uint64(value), err
}

// Applied returns the last log index reflected in the store.
func (m *Machine) Applied() uint64 { return m.applied }

// Close closes the store.
func (m *Machine) Close() error { return m.db.Close() }

// Snapshot serialises the whole state, sessions and applied index included.
func (m *Machine) Snapshot() ([]byte, error) {
	data, err := m.db.Dump()
	if err != nil {
		return nil, err
	}
	var buffer bytes.Buffer
	err = gob.NewEncoder(&buffer).Encode(data)
	return buffer.Bytes(), err
}

// Restore replaces the state with a snapshot taken at index, if it is newer.
func (m *Machine) Restore(index uint64, snapshot []byte) error {
	if index <= m.applied {
		return nil
	}
	var data map[string][]byte
	if err := gob.NewDecoder(bytes.NewReader(snapshot)).Decode(&data); err != nil {
		return err
	}
	data[appliedKey] = number(index)
	if err := m.db.Replace(data); err != nil {
		return err
	}
	m.applied = index
	return nil
}

func number(n uint64) []byte { return binary.BigEndian.AppendUint64(nil, n) }
