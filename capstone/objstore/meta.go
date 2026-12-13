package objstore

import (
	"bytes"
	"crypto/sha256"
	"encoding/gob"
	"maps"
	"slices"
)

// Manifest describes one version of an object: enough to find its shards, to
// know a good one from a damaged one, and to put them back together.
type Manifest struct {
	Name    string              `json:"name"`
	Version string              `json:"version"`
	Size    int                 `json:"size"`
	Hash    [sha256.Size]byte   `json:"hash"`
	Shards  [][sha256.Size]byte `json:"shards"` // each one's hash
	Nodes   []string            `json:"nodes"`  // where each one belongs
}

// Catalog is everything that shard files are allowed to belong to.
type Catalog struct {
	Objects []Manifest        `json:"objects"`
	Pending map[string]string `json:"pending"` // version -> name, being written
	Keepers []string          `json:"keepers"` // the nodes that vote on all this
}

const (
	opBegin = iota + 1
	opCommit
	opAbort
	opDelete
	opGet
	opList
	opMove
)

type command struct {
	Op       int
	Name     string
	Version  string
	Manifest Manifest
	Index    int    // of the shard to move
	From, To string // the nodes
}

type result struct {
	OK       bool
	Manifest Manifest
	Catalog  Catalog
}

// ANCHOR: machine

// machine is the metadata, replicated by Raft. It is held in memory and rebuilt
// from the log and its snapshots.
//
// A version is pending from before its first shard is written until it is
// committed or aborted, and once gone it never comes back. So a shard file
// whose version is neither pending nor live is rubbish for certain.
type machine struct {
	Objects map[string]Manifest
	Pending map[string]string
	Index   uint64 // of the last command applied
}

func newMachine() *machine {
	return &machine{Objects: map[string]Manifest{}, Pending: map[string]string{}}
}

func (m *machine) apply(c command) result {
	switch c.Op {
	case opBegin:
		m.Pending[c.Version] = c.Name
	case opCommit:
		// Refused if the version was aborted: its shards may be gone.
		if name, ok := m.Pending[c.Version]; !ok || name != c.Name {
			return result{}
		}
		delete(m.Pending, c.Version)
		m.Objects[c.Name] = c.Manifest
	case opAbort:
		delete(m.Pending, c.Version)
	case opDelete:
		delete(m.Objects, c.Name)
	case opGet:
		manifest, ok := m.Objects[c.Name]
		return result{OK: ok, Manifest: manifest}
	case opMove:
		o, ok := m.Objects[c.Name]
		if !ok || o.Version != c.Version || c.Index >= len(o.Nodes) || o.Nodes[c.Index] != c.From ||
			slices.Contains(o.Nodes, c.To) {
			return result{}
		}
		// A copy: earlier answers share the old slice.
		o.Nodes = slices.Clone(o.Nodes)
		o.Nodes[c.Index] = c.To
		m.Objects[c.Name] = o
	case opList:
		catalog := Catalog{Pending: maps.Clone(m.Pending)}
		for _, name := range slices.Sorted(maps.Keys(m.Objects)) {
			catalog.Objects = append(catalog.Objects, m.Objects[name])
		}
		return result{OK: true, Catalog: catalog}
	}
	return result{OK: true}
}

// ANCHOR_END: machine

// The rest makes machine a group.Machine.

func (m *machine) Apply(index uint64, data []byte) (any, error) {
	m.Index = index
	if len(data) == 0 { // a new leader's no-op
		return nil, nil
	}
	var c command
	if err := gob.NewDecoder(bytes.NewReader(data)).Decode(&c); err != nil {
		return nil, err
	}
	return m.apply(c), nil
}

func (m *machine) Applied() uint64 { return m.Index } // in memory: zero after a restart

func (m *machine) Close() error { return nil }

func (m *machine) Snapshot() ([]byte, error) {
	var out bytes.Buffer
	err := gob.NewEncoder(&out).Encode(m)
	return out.Bytes(), err
}

func (m *machine) Restore(index uint64, snapshot []byte) error {
	if index <= m.Index {
		return nil
	}
	fresh := newMachine()
	if err := gob.NewDecoder(bytes.NewReader(snapshot)).Decode(fresh); err != nil {
		return err
	}
	*m = *fresh
	return nil
}
