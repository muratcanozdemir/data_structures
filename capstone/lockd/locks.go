// Package lockd is a lock service in the style of Chubby: a Multi-Paxos group
// that grants leases. Every grant carries a fencing token that only ever grows,
// so the resource being protected can refuse a holder whose lease has lapsed
// without it noticing.
package lockd

import "time"

// Operations.
const (
	Acquire = "acquire"
	Renew   = "renew"
	Release = "release"
)

// Command is one request, as agreed through Paxos. Now is stamped by the leader
// so that every replica judges expiry from the same time.
type Command struct {
	ID          string
	Op          string
	Name, Owner string
	Token       uint64
	TTL         time.Duration
	Now         time.Time
}

// Result is the outcome of a command.
type Result struct {
	OK     bool   `json:"ok"`
	Holder string `json:"holder,omitempty"`
	Token  uint64 `json:"token,omitempty"`
}

type lock struct {
	owner   string
	token   uint64
	expires time.Time
}

// table is the replicated state. It never reads a clock.
type table struct {
	clock time.Time // the latest time any command has carried
	locks map[string]lock
}

func newTable() *table { return &table{locks: map[string]lock{}} }

// ANCHOR: apply

// apply executes the command chosen for a slot.
func (t *table) apply(slot uint64, c Command) Result {
	// A new leader with a slow clock must not turn time back.
	if c.Now.After(t.clock) {
		t.clock = c.Now
	}
	held, exists := t.locks[c.Name]
	if exists && !t.clock.Before(held.expires) {
		delete(t.locks, c.Name)
		exists = false
	}
	switch c.Op {
	case Acquire:
		if exists && held.owner != c.Owner {
			return Result{Holder: held.owner}
		}
		// Slots only increase, which makes the slot a ready-made fencing token.
		t.locks[c.Name] = lock{c.Owner, slot, t.clock.Add(c.TTL)}
		return Result{OK: true, Holder: c.Owner, Token: slot}
	case Renew, Release:
		if !exists || held.owner != c.Owner || held.token != c.Token {
			return Result{Holder: held.owner}
		}
		if c.Op == Release {
			delete(t.locks, c.Name)
		} else {
			held.expires = t.clock.Add(c.TTL)
			t.locks[c.Name] = held
		}
		return Result{OK: true, Holder: c.Owner, Token: held.token}
	}
	return Result{}
}

// ANCHOR_END: apply
