package paxos

import "cmp"

// Ballot numbers a leadership attempt. The node name makes it unique.
type Ballot struct {
	Round uint64
	Node  string
}

// Less orders ballots by round, then node.
func (b Ballot) Less(o Ballot) bool {
	return cmp.Or(cmp.Compare(b.Round, o.Round), cmp.Compare(b.Node, o.Node)) < 0
}

// Entry is what a node knows about one slot. An empty value is a no-op.
type Entry struct {
	Slot   uint64
	Ballot Ballot // under which the value was accepted
	Value  []byte
	Chosen bool
}

// Snapshot stands for every slot up to Slot: Data is the caller's state after
// applying them.
type Snapshot struct {
	Slot uint64
	Data []byte
}

// MessageType says what a message is.
type MessageType uint8

const (
	Prepare   MessageType = iota + 1 // phase 1 request, for every slot after Slot
	Promise                          // phase 1 reply, with what was accepted
	Accept                           // phase 2 request
	Accepted                         // phase 2 reply
	Heartbeat                        // leader is alive; slots up to Slot are chosen
	Fetch                            // send me chosen slots after Slot
	Learn                            // chosen values
)

// Message is every request and reply.
type Message struct {
	Type     MessageType
	From, To string
	Ballot   Ballot
	Slot     uint64
	Value    []byte
	Entries  []Entry
	Snapshot *Snapshot // replaces entries the sender has discarded
	Reject   bool      // the sender has promised Ballot, which is higher
}

type role int

const (
	follower role = iota
	candidate
	leader
)

const (
	heartbeatTicks = 2
	// What one Learn holds at most, though always at least one slot. The rest
	// is asked for again.
	fetchBatch = 256     // slots
	fetchBytes = 4 << 20 // of values
)
