package raft

// Entry is one command in the replicated log. An entry with no command is the
// no-op a new leader appends, or a new membership.
type Entry struct {
	Index, Term uint64
	Command     []byte
	Members     *Membership
}

// HardState must be durable before a node answers anyone.
type HardState struct {
	Term uint64
	Vote string
}

// Snapshot is the state machine after applying everything up to Index.
type Snapshot struct {
	Index, Term uint64
	Data        []byte
	Members     Membership // as of Index
}

// MessageType says which of the Raft RPCs a message is.
type MessageType uint8

const (
	VoteRequest MessageType = iota + 1
	VoteResponse
	AppendRequest
	AppendResponse
	SnapshotRequest // answered with AppendResponse
	PreVoteRequest  // Term is the one the sender would campaign in
	PreVoteResponse // Term echoes that, unless rejected
)

// Message is every Raft request and response.
type Message struct {
	Type     MessageType
	From, To string
	Term     uint64
	// Index is the candidate's last index (VoteRequest), the index preceding
	// Entries (AppendRequest), the index now matched (AppendResponse), or the
	// preceding index that was refused (rejected AppendResponse).
	Index    uint64
	LogTerm  uint64 // term of the entry at Index, in requests
	Entries  []Entry
	Commit   uint64
	Reject   bool
	Hint     uint64 // after a rejection, where the leader should try next
	Snapshot *Snapshot
}

// Role is what a node currently is.
type Role int

const (
	Follower Role = iota
	Candidate
	Leader
	PreCandidate // asking whether it could win, before disturbing anyone
)
