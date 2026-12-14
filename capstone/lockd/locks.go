// Package lockd is a lock service in the style of Chubby: a Multi-Paxos group
// that grants leases. Every grant carries a fencing token that only ever grows,
// so the resource being protected can refuse a holder whose lease has lapsed
// without it noticing.
package lockd

import (
	"bytes"
	"encoding/gob"
	"maps"
	"slices"
	"time"
)

// Operations.
const (
	Acquire = "acquire"
	Renew   = "renew"
	Release = "release"
)

// Command is one request, as agreed through Paxos. Lapsed lists the leases that
// had run out by the proposing leader's clock, so that every replica drops the
// same ones at the same point in the log.
type Command struct {
	ID          string
	Op          string
	Name, Owner string
	Token       uint64
	TTL         time.Duration
	Lapsed      []Lapse
}

// Lapse names one lease, by the slot that last granted or renewed it, so that it
// cannot end a lease renewed since.
type Lapse struct {
	Name string
	Slot uint64
}

// Result is the outcome of a command.
type Result struct {
	OK     bool   `json:"ok"`
	Holder string `json:"holder,omitempty"`
	Token  uint64 `json:"token,omitempty"`
}

type lock struct {
	Owner string
	Token uint64
	TTL   time.Duration
	Slot  uint64 // of the last grant or renewal
}

// table is the replicated state, and beside it, not replicated, when this node
// applied each grant.
type table struct {
	locks map[string]lock
	now   func() time.Duration
	since map[string]time.Duration // by lock name
}

func newTable(now func() time.Duration) *table {
	return &table{locks: map[string]lock{}, now: now, since: map[string]time.Duration{}}
}

// ANCHOR: lapsed

// lapsed lists the leases that have run out on this node's clock. It counts from
// when the node applied the grant, which is after the holder asked for it, so
// however long the message took, the lease is never cut short.
func (t *table) lapsed() []Lapse {
	var out []Lapse
	for _, name := range slices.Sorted(maps.Keys(t.locks)) {
		if held := t.locks[name]; t.now()-t.since[name] >= held.TTL {
			out = append(out, Lapse{name, held.Slot})
		}
	}
	return out
}

// ANCHOR_END: lapsed

// ANCHOR: apply

// apply executes the command chosen for a slot.
func (t *table) apply(slot uint64, c Command) Result {
	for _, l := range c.Lapsed {
		if held, ok := t.locks[l.Name]; ok && held.Slot == l.Slot {
			delete(t.locks, l.Name)
			delete(t.since, l.Name)
		}
	}
	held, exists := t.locks[c.Name]
	switch c.Op {
	case Acquire:
		if exists && held.Owner != c.Owner {
			return Result{Holder: held.Owner}
		}
		// Slots only increase, which makes the slot a ready-made fencing token.
		t.grant(c.Name, lock{c.Owner, slot, c.TTL, slot})
		return Result{OK: true, Holder: c.Owner, Token: slot}
	case Renew, Release:
		if !exists || held.Owner != c.Owner || held.Token != c.Token {
			return Result{Holder: held.Owner}
		}
		if c.Op == Release {
			delete(t.locks, c.Name)
			delete(t.since, c.Name)
		} else {
			held.TTL, held.Slot = c.TTL, slot
			t.grant(c.Name, held)
		}
		return Result{OK: true, Holder: c.Owner, Token: held.Token}
	}
	return Result{}
}

// ANCHOR_END: apply

func (t *table) grant(name string, held lock) {
	t.locks[name], t.since[name] = held, t.now()
}

type savedTable struct {
	Locks map[string]lock
}

func (t *table) snapshot() ([]byte, error) {
	var buffer bytes.Buffer
	err := gob.NewEncoder(&buffer).Encode(savedTable{t.locks})
	return buffer.Bytes(), err
}

// restoreTable starts every lease afresh: this node cannot tell how much of
// each had passed.
func restoreTable(data []byte, now func() time.Duration) (*table, error) {
	var saved savedTable
	if err := gob.NewDecoder(bytes.NewReader(data)).Decode(&saved); err != nil {
		return nil, err
	}
	t := newTable(now)
	for name, held := range saved.Locks {
		if held.TTL == 0 { // saved before leases carried their length
			held.TTL = maxTTL
		}
		t.grant(name, held)
	}
	return t, nil
}
