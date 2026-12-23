// Package raft implements the Raft consensus algorithm as a state machine with
// no goroutines, clocks or network of its own. The caller feeds it ticks and
// messages, sends what Messages returns and applies what Committed returns.
// This keeps it testable under simulated failures. It is not safe for
// concurrent use.
//
// Membership changes one server at a time, and elections are preceded by a
// pre-vote, both as in Ongaro's thesis.
package raft

import (
	"fmt"
	"math/rand/v2"
	"slices"
)

// Config describes one member. Zero tick counts select the defaults.
type Config struct {
	ID string
	// Peers are the other voters when the group was first formed. Later changes
	// are found in the log, which overrides this.
	Peers []string
	// Join starts a server that was not among them. It takes no part in
	// elections until the log says that it is a voter.
	Join           bool
	ElectionTicks  int // timeouts are drawn from [ElectionTicks, 2×)
	HeartbeatTicks int
	Rand           *rand.Rand
	Storage        Storage
	// Fatal, if set, is called once if storage fails, in place of a panic. The
	// node sends nothing and hands out nothing from then on.
	Fatal func(error)
}

// What one AppendRequest holds at most, though always at least one entry: a
// follower far behind is brought up to date a piece at a time, and no message is
// too large to be received.
const (
	maxBatch      = 256     // entries
	maxBatchBytes = 4 << 20 // of commands
)

// Node is one member of a Raft group.
type Node struct {
	config Config

	role     Role
	state    HardState
	leader   string
	snapshot Snapshot
	entries  []Entry // those after the snapshot
	commit   uint64
	applied  uint64

	initial   Membership // before the first change
	members   Membership
	membersAt uint64 // index of the entry that set members

	votes       map[string]bool
	active      map[string]bool // peers heard from since the leader last checked
	unchecked   int             // ticks since then
	next, match map[string]uint64
	// inFlight counts the ticks left before a snapshot, or a batch with more to
	// follow, is sent to a peer again. Until it has been answered for, sending
	// it with every heartbeat and proposal would only add to the queue.
	inFlight map[string]int
	elapsed  int
	timeout  int

	outbox   []Message
	incoming *Snapshot // a snapshot the state machine has yet to restore
	failed   bool      // storage failed, so nothing more may leave this node
}

// New creates a node, resuming from whatever its storage holds.
func New(config Config) (*Node, error) {
	if config.ElectionTicks == 0 {
		config.ElectionTicks = 10
	}
	if config.HeartbeatTicks == 0 {
		config.HeartbeatTicks = 2
	}
	if config.Rand == nil {
		config.Rand = rand.New(rand.NewPCG(rand.Uint64(), rand.Uint64()))
	}
	state, snapshot, entries, err := config.Storage.Load()
	if err != nil {
		return nil, err
	}
	n := &Node{config: config, state: state, snapshot: snapshot, entries: entries,
		commit: snapshot.Index, applied: snapshot.Index}
	if !config.Join {
		n.initial.Voters = append(slices.Clone(config.Peers), config.ID)
		slices.Sort(n.initial.Voters)
	}
	n.reconfigure()
	if snapshot.Index > 0 {
		n.incoming = &snapshot
	}
	n.resetTimer()
	return n, nil
}

// Role returns the node's current role.
func (n *Node) Role() Role { return n.role }

// Term returns the current term.
func (n *Node) Term() uint64 { return n.state.Term }

// Leader returns the leader this node knows of, or "".
func (n *Node) Leader() string { return n.leader }

// LastIndex returns the index of the newest log entry.
func (n *Node) LastIndex() uint64 { return n.snapshot.Index + uint64(len(n.entries)) }

// SnapshotIndex returns the index up to which the log has been compacted.
func (n *Node) SnapshotIndex() uint64 { return n.snapshot.Index }

// Messages returns and clears the messages waiting to be sent. Losing,
// repeating or reordering them is safe.
func (n *Node) Messages() []Message {
	if n.failed {
		return nil
	}
	out := n.outbox
	n.outbox = nil
	return out
}

// Committed returns what the state machine must do next: restore the snapshot,
// if there is one, then apply the entries in order.
func (n *Node) Committed() (*Snapshot, []Entry) {
	if n.failed {
		return nil, nil
	}
	snapshot := n.incoming
	n.incoming = nil
	var entries []Entry
	if n.commit > n.applied {
		entries = slices.Clone(n.entries[n.applied-n.snapshot.Index : n.commit-n.snapshot.Index])
		n.applied = n.commit
	}
	return snapshot, entries
}

// Tick advances the node's clock by one step.
func (n *Node) Tick() {
	if n.failed {
		return
	}
	n.elapsed++
	if n.role == Leader {
		if n.unchecked++; n.unchecked >= n.config.ElectionTicks {
			// A leader that cannot reach a quorum must stop: its followers may
			// hear it and so refuse to replace it.
			if !n.quorum(func(id string) bool { return id == n.config.ID || n.active[id] }) {
				n.follow(n.state.Term, "")
				return
			}
			clear(n.active)
			n.unchecked = 0
		}
		for peer := range n.inFlight {
			if n.inFlight[peer]--; n.inFlight[peer] <= 0 {
				delete(n.inFlight, peer) // lost, or so it seems
			}
		}
		if n.elapsed >= n.config.HeartbeatTicks {
			n.broadcast()
		}
	} else if n.elapsed >= n.timeout {
		if n.mayCampaign() {
			n.preCampaign()
		} else {
			n.leader = ""
			n.resetTimer()
		}
	}
}

// Propose appends a command if this node is leader. The command takes effect
// only if an entry with this index and term is later committed.
func (n *Node) Propose(command []byte) (index, term uint64, ok bool) {
	if n.role != Leader || n.failed {
		return 0, 0, false
	}
	n.appendEntry(Entry{Command: command})
	return n.LastIndex(), n.state.Term, true
}

// Compact replaces the log up to index with a snapshot of the state machine,
// which must already have applied that far.
func (n *Node) Compact(index uint64, data []byte) error {
	if index <= n.snapshot.Index {
		return nil
	}
	if index > n.applied {
		return fmt.Errorf("cannot compact to %d, only %d applied", index, n.applied)
	}
	term, _ := n.termAt(index)
	members, _ := n.membersUpTo(index)
	n.entries = slices.Clone(n.entries[index-n.snapshot.Index:])
	n.snapshot = Snapshot{Index: index, Term: term, Data: data, Members: members}
	n.reconfigure()
	return n.config.Storage.SaveSnapshot(n.snapshot, n.state, n.entries)
}

// Step processes a message from another member.
func (n *Node) Step(m Message) {
	if n.failed {
		return
	}
	switch m.Type { // these two must not move anyone to a new term
	case PreVoteRequest:
		n.onPreVoteRequest(m)
		return
	case PreVoteResponse:
		n.onPreVoteResponse(m)
		return
	}
	if m.Term > n.state.Term {
		n.follow(m.Term, "")
	}
	if m.Term < n.state.Term {
		switch m.Type { // tell a stale sender about the newer term
		case VoteRequest:
			n.send(Message{Type: VoteResponse, To: m.From, Reject: true})
		case AppendRequest, SnapshotRequest:
			n.send(Message{Type: AppendResponse, To: m.From, Reject: true})
		}
		return
	}
	switch m.Type {
	case VoteRequest:
		n.onVoteRequest(m)
	case VoteResponse:
		n.onVoteResponse(m)
	case AppendRequest:
		n.onAppend(m)
	case AppendResponse:
		n.onAppendResponse(m)
	case SnapshotRequest:
		n.onSnapshot(m)
	}
}

// ANCHOR: prevote

// onPreVoteRequest says whether this node would vote for the sender, and
// changes nothing. It refuses while it has a leader, so a server that was cut
// off, or removed, cannot depose one that the others can hear.
func (n *Node) onPreVoteRequest(m Message) {
	hasLeader := n.role == Leader || (n.leader != "" && n.elapsed < n.config.ElectionTicks)
	granted := m.Term > n.state.Term && !hasLeader && n.upToDate(m)
	reply := Message{Type: PreVoteResponse, To: m.From, Reject: !granted}
	if granted {
		n.sendIn(m.Term, reply)
	} else {
		n.send(reply)
	}
}

// ANCHOR_END: prevote

func (n *Node) onPreVoteResponse(m Message) {
	switch {
	case m.Reject:
		if m.Term > n.state.Term {
			n.follow(m.Term, "")
		}
	case n.role == PreCandidate && m.Term == n.state.Term+1:
		n.votes[m.From] = true
		if n.quorum(func(id string) bool { return n.votes[id] }) {
			n.campaign()
		}
	}
}

// Never elect a candidate whose log is behind ours.
func (n *Node) upToDate(m Message) bool {
	lastTerm, _ := n.termAt(n.LastIndex())
	return m.LogTerm > lastTerm || (m.LogTerm == lastTerm && m.Index >= n.LastIndex())
}

// onVoteRequest does not ask whether this node thinks the candidate, or itself,
// is a voter: its log may be behind.
func (n *Node) onVoteRequest(m Message) {
	granted := n.upToDate(m) && (n.state.Vote == "" || n.state.Vote == m.From)
	if granted {
		n.role = Follower
		n.state.Vote = m.From
		n.saveState()
		n.resetTimer()
	}
	n.send(Message{Type: VoteResponse, To: m.From, Reject: !granted})
}

func (n *Node) onVoteResponse(m Message) {
	if n.role != Candidate || m.Reject {
		return
	}
	n.votes[m.From] = true
	if n.quorum(func(id string) bool { return n.votes[id] }) {
		n.lead()
	}
}

func (n *Node) onAppend(m Message) {
	n.follow(m.Term, m.From)
	n.resetTimer()
	prev, prevTerm, entries := m.Index, m.LogTerm, m.Entries
	if prev < n.snapshot.Index {
		// What the snapshot covers is committed, so it already matches.
		covered := n.snapshot.Index - prev
		if covered >= uint64(len(entries)) {
			n.send(Message{Type: AppendResponse, To: m.From, Index: n.snapshot.Index})
			return
		}
		entries = entries[covered:]
		prev, prevTerm = n.snapshot.Index, n.snapshot.Term
	}
	if term, ok := n.termAt(prev); !ok || term != prevTerm {
		hint := n.LastIndex()
		if ok { // skip the whole conflicting term at once
			for hint = prev - 1; hint > n.snapshot.Index; hint-- {
				if t, _ := n.termAt(hint); t != term {
					break
				}
			}
		}
		n.send(Message{Type: AppendResponse, To: m.From, Reject: true, Index: m.Index, Hint: hint})
		return
	}
	for i, entry := range entries {
		if term, ok := n.termAt(entry.Index); ok && term == entry.Term {
			continue
		}
		fresh := entries[i:]
		keep := entry.Index - n.snapshot.Index - 1
		n.entries = append(n.entries[:keep:keep], fresh...)
		n.must(n.config.Storage.Append(fresh))
		n.reconfigure()
		break
	}
	match := prev + uint64(len(entries))
	// Entries past match are unverified, so they must not be committed yet.
	n.commit = max(n.commit, min(m.Commit, match))
	n.send(Message{Type: AppendResponse, To: m.From, Index: match})
}

func (n *Node) onAppendResponse(m Message) {
	if _, known := n.next[m.From]; n.role != Leader || !known {
		return
	}
	n.active[m.From] = true
	if m.Reject {
		if m.Index <= n.match[m.From] {
			return // an old reply
		}
		delete(n.inFlight, m.From)
		n.next[m.From] = max(n.match[m.From]+1, min(m.Index, m.Hint+1))
		n.replicate(m.From)
		return
	}
	if m.Index <= n.match[m.From] {
		return
	}
	delete(n.inFlight, m.From)
	n.match[m.From] = m.Index
	n.next[m.From] = max(n.next[m.From], m.Index+1)
	if n.advanceCommit() {
		n.broadcast() // let followers apply without waiting for a heartbeat
		n.retire()
	} else if n.next[m.From] <= n.LastIndex() {
		n.replicate(m.From)
	}
}

func (n *Node) onSnapshot(m Message) {
	n.follow(m.Term, m.From)
	n.resetTimer()
	s := *m.Snapshot
	if s.Index <= n.commit {
		n.send(Message{Type: AppendResponse, To: m.From, Index: n.commit})
		return
	}
	var suffix []Entry
	if term, ok := n.termAt(s.Index); ok && term == s.Term {
		suffix = slices.Clone(n.entries[s.Index-n.snapshot.Index:])
	}
	n.snapshot, n.entries = s, suffix
	n.commit, n.applied = s.Index, s.Index
	n.incoming = &s
	n.reconfigure()
	n.must(n.config.Storage.SaveSnapshot(s, n.state, suffix))
	n.send(Message{Type: AppendResponse, To: m.From, Index: s.Index})
}

// follow makes the node a follower in the given term.
func (n *Node) follow(term uint64, leader string) {
	if n.role == Leader {
		n.resetTimer() // elapsed was counting heartbeats
	}
	n.role, n.leader = Follower, leader
	if term > n.state.Term {
		n.state = HardState{Term: term} // one vote per term
		n.saveState()
	}
}

func (n *Node) preCampaign() {
	n.role, n.leader = PreCandidate, ""
	n.resetTimer()
	n.votes = map[string]bool{n.config.ID: true}
	if n.quorum(func(id string) bool { return n.votes[id] }) {
		n.campaign()
		return
	}
	n.requestVotes(PreVoteRequest, n.state.Term+1)
}

func (n *Node) campaign() {
	n.role, n.leader = Candidate, ""
	n.state = HardState{Term: n.state.Term + 1, Vote: n.config.ID}
	n.saveState()
	n.resetTimer()
	n.votes = map[string]bool{n.config.ID: true}
	if n.quorum(func(id string) bool { return n.votes[id] }) {
		n.lead()
		return
	}
	n.requestVotes(VoteRequest, n.state.Term)
}

func (n *Node) requestVotes(kind MessageType, term uint64) {
	lastTerm, _ := n.termAt(n.LastIndex())
	for _, peer := range n.members.Voters {
		if peer != n.config.ID {
			n.sendIn(term, Message{Type: kind, To: peer, Index: n.LastIndex(), LogTerm: lastTerm})
		}
	}
}

func (n *Node) lead() {
	n.role, n.leader = Leader, n.config.ID
	n.next, n.match, n.inFlight = map[string]uint64{}, map[string]uint64{}, map[string]int{}
	n.active, n.unchecked = map[string]bool{}, 0
	for _, peer := range n.peers() {
		n.next[peer] = n.LastIndex() + 1
	}
	// Committing an entry of this term also commits everything before it.
	n.appendEntry(Entry{})
}

// appendEntry is how a leader adds to its own log.
func (n *Node) appendEntry(entry Entry) {
	entry.Index, entry.Term = n.LastIndex()+1, n.state.Term
	n.entries = append(n.entries, entry)
	n.must(n.config.Storage.Append([]Entry{entry}))
	n.reconfigure()
	n.advanceCommit()
	n.broadcast()
	n.retire()
}

// retire makes a leader that removed itself step down, once that is committed.
// Until then it goes on leading, without counting its own copy.
func (n *Node) retire() {
	if n.role == Leader && n.commit >= n.membersAt && !n.members.Voter(n.config.ID) {
		n.broadcast() // so that the others know it committed
		n.follow(n.state.Term, "")
	}
}

func (n *Node) broadcast() {
	n.elapsed = 0
	for _, peer := range n.peers() {
		n.replicate(peer)
	}
}

// replicate sends peer what it is missing, or a bare heartbeat.
func (n *Node) replicate(peer string) {
	if n.inFlight[peer] > 0 {
		n.probe(peer)
		return
	}
	if n.next[peer] <= n.snapshot.Index { // those entries are gone
		s := n.snapshot
		n.inFlight[peer] = n.config.ElectionTicks
		n.send(Message{Type: SnapshotRequest, To: peer, Snapshot: &s})
		return
	}
	prev := n.next[peer] - 1
	prevTerm, _ := n.termAt(prev)
	rest := n.entries[prev-n.snapshot.Index:]
	entries := batch(rest)
	if len(entries) < len(rest) {
		n.inFlight[peer] = n.config.ElectionTicks
	}
	n.send(Message{Type: AppendRequest, To: peer, Index: prev, LogTerm: prevTerm,
		Entries: slices.Clone(entries), Commit: n.commit})
}

// probe is a heartbeat that the peer accepts however far behind it is: it
// names an entry the peer is known to hold, or else the start of the log. A
// refusal would have the leader send again what is still on its way.
func (n *Node) probe(peer string) {
	prev := n.match[peer]
	prevTerm, ok := n.termAt(prev)
	if !ok {
		prev, prevTerm = 0, 0
	}
	n.send(Message{Type: AppendRequest, To: peer, Index: prev, LogTerm: prevTerm, Commit: n.commit})
}

// batch is the start of entries that goes in one message.
func batch(entries []Entry) []Entry {
	size := 0
	for i, e := range entries {
		size += len(e.Command)
		if i == maxBatch || (i > 0 && size > maxBatchBytes) {
			return entries[:i]
		}
	}
	return entries
}

func (n *Node) advanceCommit() bool {
	for index := n.LastIndex(); index > n.commit; index-- {
		if term, _ := n.termAt(index); term != n.state.Term {
			break // older terms are never committed by counting replicas
		}
		if n.quorum(func(id string) bool { return id == n.config.ID || n.match[id] >= index }) {
			n.commit = index
			return true
		}
	}
	return false
}

func (n *Node) termAt(index uint64) (uint64, bool) {
	switch {
	case index == n.snapshot.Index:
		return n.snapshot.Term, true
	case index > n.snapshot.Index && index <= n.LastIndex():
		return n.entries[index-n.snapshot.Index-1].Term, true
	}
	return 0, false
}

func (n *Node) resetTimer() {
	n.elapsed = 0
	// Randomised so that nodes rarely campaign at the same time.
	n.timeout = n.config.ElectionTicks + n.config.Rand.IntN(n.config.ElectionTicks)
}

func (n *Node) send(m Message) { n.sendIn(n.state.Term, m) }

func (n *Node) sendIn(term uint64, m Message) {
	m.From, m.Term = n.config.ID, term
	n.outbox = append(n.outbox, m)
}

func (n *Node) saveState() { n.must(n.config.Storage.SetHardState(n.state)) }

// must gives up if storage fails: carrying on could break promises that were
// never written down.
func (n *Node) must(err error) {
	switch {
	case err == nil:
	case n.config.Fatal == nil:
		panic(fmt.Sprintf("raft %s: storage failed: %v", n.config.ID, err))
	case !n.failed:
		n.failed = true
		n.config.Fatal(err)
	}
}
