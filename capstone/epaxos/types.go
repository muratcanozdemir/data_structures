package epaxos

import (
	"cmp"
	"fmt"
	"slices"
)

// Op is what a command does to its key.
type Op uint8

const (
	Noop   Op = iota // chosen by a recovery for a slot whose command nobody has
	Put              // set the key to the value
	Append           // add the value to the end of the key
	Get              // read the key
)

// Command is one operation on one key. Two commands interfere if they have the
// same key, reads included.
type Command struct {
	Op    Op
	Key   string
	Value string
}

// Instance names a slot: the Slot-th command led by replica Replica.
type Instance struct{ Replica, Slot int }

func (i Instance) String() string { return fmt.Sprintf("%d.%d", i.Replica, i.Slot) }

// Ballot orders the attempts to decide one instance. The zero round is the
// instance's own replica; a recovery takes a higher round.
type Ballot struct{ Round, Replica int }

// Less orders ballots by round, then replica.
func (b Ballot) Less(o Ballot) bool {
	return cmp.Or(cmp.Compare(b.Round, o.Round), cmp.Compare(b.Replica, o.Replica)) < 0
}

// Attrs is what a cluster agrees on for an instance.
type Attrs struct {
	Cmd  Command
	Seq  int   // orders commands that depend on each other in a cycle
	Deps []int // for each row, the last slot the command comes after, or -1
}

func (a Attrs) equal(b Attrs) bool {
	return a.Cmd == b.Cmd && a.Seq == b.Seq && slices.Equal(a.Deps, b.Deps)
}

func (a Attrs) clone() Attrs {
	a.Deps = slices.Clone(a.Deps)
	return a
}

// covers reports whether the command comes after instance i.
func (a Attrs) covers(i Instance) bool { return i.Replica < len(a.Deps) && a.Deps[i.Replica] >= i.Slot }

// Status is how far an instance has come at one replica.
type Status uint8

const (
	None Status = iota
	PreAccepted
	Accepted
	Committed
)

// Kind says what a message is.
type Kind uint8

const (
	PreAccept Kind = iota + 1
	PreAcceptReply
	Accept
	AcceptReply
	Commit
	Prepare
	PrepareReply
	TryPreAccept
	TryPreAcceptReply
	Reject // the sender has promised Ballot, which is higher
	Sync   // Top is the highest slot the sender has seen in each row
)

// Message is every request and reply.
type Message struct {
	Kind     Kind
	From, To int
	Inst     Instance
	Ballot   Ballot
	Attrs    Attrs

	Committed []bool // PreAcceptReply: the proposed dependency in each row is committed here

	Status   Status // PrepareReply: what the sender has
	Accepted Ballot // PrepareReply: the ballot under which it took it
	AsSent   bool   // PreAcceptReply, PrepareReply: it is what the instance's replica proposed

	OK       bool     // TryPreAcceptReply: the sender now holds the attributes
	Blocked  bool     // TryPreAcceptReply: a command is in the way
	Conflict Instance // TryPreAcceptReply: that command
	Decided  bool     // TryPreAcceptReply: and it is committed

	Top []int // Sync
}
