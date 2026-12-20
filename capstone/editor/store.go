// Package editor is the server side of the collaborative text editor. It keeps
// each document as the set of operations made on it and passes on the ones a
// browser or another server lacks. Only the browsers turn them into text.
package editor

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"regexp"
	"sync"
	"unicode/utf8"

	"github.com/muratcanozdemir/data_structures/capstone/disk"
	"github.com/muratcanozdemir/data_structures/capstone/record"
	"github.com/muratcanozdemir/data_structures/capstone/vclock"
)

const (
	batch   = 2000    // most operations in one message
	maxTime = 1 << 50 // JavaScript numbers are exact well beyond this
)

var validName = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// Op is one edit: inserting a character after another, or deleting one. Its
// name is (Replica, N): the N-th edit made by that replica.
type Op struct {
	Replica string      `json:"r"`
	N       uint64      `json:"n"`
	Time    uint64      `json:"t"`             // Lamport time
	Ref     *vclock.Dot `json:"ref,omitempty"` // inserted after, or deleted; nil is the start
	Char    string      `json:"c,omitempty"`
	Delete  bool        `json:"del,omitempty"`
}

type document struct {
	log   []Op            // in arrival order, which never puts an effect before its cause
	by    map[string][]Op // by[r][n-1] is the n-th edit of r
	clock vclock.Clock
}

// admits reports whether op is well formed and everything it depends on is
// here. Rejecting the rest keeps every stored operation applicable.
func (d *document) admits(op Op) bool {
	if !validName.MatchString(op.Replica) || op.N != d.clock[op.Replica]+1 || op.Time > maxTime {
		return false
	}
	if op.N > 1 && op.Time <= d.by[op.Replica][op.N-2].Time {
		return false
	}
	if op.Delete {
		if op.Ref == nil || op.Char != "" {
			return false
		}
	} else if utf8.RuneCountInString(op.Char) != 1 {
		return false
	}
	if op.Ref == nil {
		return op.Time > 0
	}
	if op.Ref.Counter == 0 || !d.clock.Covers(*op.Ref) {
		return false
	}
	target := d.by[op.Ref.Node][op.Ref.Counter-1]
	return !target.Delete && op.Time > target.Time
}

func (d *document) add(op Op) {
	d.log = append(d.log, op)
	d.by[op.Replica] = append(d.by[op.Replica], op)
	d.clock[op.Replica] = op.N
}

// Store holds the documents of one server. It is safe for concurrent use.
type Store struct {
	mu   sync.Mutex
	log  *record.Log
	docs map[string]*document
}

type entry struct {
	Doc string `json:"doc"`
	Ops []Op   `json:"ops"`
}

// Open loads the documents stored in dir.
func Open(dir string) (*Store, error) { return OpenOn(disk.OS, dir) }

// OpenOn is Open on the given disk.
func OpenOn(on disk.FS, dir string) (*Store, error) {
	if err := on.MkdirAll(dir); err != nil {
		return nil, err
	}
	log, records, err := record.OpenOn(on, filepath.Join(dir, "ops.log"))
	if err != nil {
		return nil, err
	}
	s := &Store{log: log, docs: map[string]*document{}}
	for _, data := range records {
		var e entry
		if err := json.Unmarshal(data, &e); err != nil {
			log.Close()
			return nil, fmt.Errorf("reading %s: %w", dir, err)
		}
		d := s.document(e.Doc)
		for _, op := range e.Ops {
			if !d.admits(op) {
				log.Close()
				return nil, errors.New("stored operations are out of order in " + dir)
			}
			d.add(op)
		}
	}
	return s, nil
}

// Close closes the log.
func (s *Store) Close() error { return s.log.Close() }

func (s *Store) document(name string) *document {
	d := s.docs[name]
	if d == nil {
		d = &document{by: map[string][]Op{}, clock: vclock.Clock{}}
		s.docs[name] = d
	}
	return d
}

// Message is what two replicas tell each other about a document: everything
// the sender has seen, and operations the receiver may lack.
type Message struct {
	Clock vclock.Clock `json:"clock"`
	Ops   []Op         `json:"ops"`
}

// Exchange stores the new operations of a message, once they are on disk, and
// answers with the ones its sender has not seen.
func (s *Store) Exchange(name string, in Message) (_ Message, err error) {
	defer exchanges.Time()(&err)
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.docs[name]
	if d == nil {
		d = &document{by: map[string][]Op{}, clock: vclock.Clock{}}
	}

	// Try them on a copy: nothing may be visible before it is durable.
	next := &document{log: d.log, by: maps.Clone(d.by), clock: maps.Clone(d.clock)}
	for _, op := range in.Ops {
		if next.admits(op) {
			next.add(op)
		}
	}
	if fresh := next.log[len(d.log):]; len(fresh) > 0 {
		data, err := json.Marshal(entry{name, fresh})
		if err != nil {
			return Message{}, err
		}
		if err := s.log.Append(data); err != nil {
			return Message{}, err
		}
		d, s.docs[name] = next, next
	}
	return Message{Clock: maps.Clone(d.clock), Ops: d.since(in.Clock)}, nil
}

// since returns up to a batch of the operations not covered by the clock.
func (d *document) since(clock vclock.Clock) []Op {
	out := []Op{}
	if maps.Equal(clock, d.clock) {
		return out
	}
	for _, op := range d.log {
		if !clock.Covers(vclock.Dot{Node: op.Replica, Counter: op.N}) {
			if out = append(out, op); len(out) == batch {
				break
			}
		}
	}
	return out
}

// Clocks reports what has been seen of every document.
func (s *Store) Clocks() map[string]vclock.Clock {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]vclock.Clock{}
	for name, d := range s.docs {
		out[name] = maps.Clone(d.clock)
	}
	return out
}
