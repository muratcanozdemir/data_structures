// Package paxos implements Multi-Paxos: agreement on a sequence of values, one
// per numbered slot. Like the raft package it has no goroutines or network. The
// caller feeds it ticks and messages, sends what Messages returns and applies
// what Chosen returns. It is not safe for concurrent use.
//
// Safety never depends on timing. Progress needs one node to be told to
// Campaign, and the others to leave it alone for long enough; deciding that is
// the caller's job.
package paxos

import (
	"bytes"
	"cmp"
	"encoding/gob"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/muratcanozdemir/data_structures/capstone/disk"
	"github.com/muratcanozdemir/data_structures/capstone/record"
)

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
	fetchBatch     = 256
)

type durable struct {
	Promised *Ballot
	Entry    *Entry
	Snapshot *Snapshot
}

// Node plays all three parts: proposer, acceptor and learner.
type Node struct {
	// Fatal, if set, is called once if storage fails, in place of a panic. The
	// node sends nothing and hands out nothing from then on.
	Fatal  func(error)
	failed bool

	id    string
	peers []string
	path  string
	disk  disk.FS
	log   *record.Log

	snapshot Snapshot
	restore  bool // Chosen has yet to hand the snapshot to the caller
	promised Ballot
	slots    map[uint64]Entry
	chosen   uint64 // every slot up to here is chosen
	applied  uint64

	role     role
	ballot   Ballot // this node's own, while campaigning or leading
	leader   string
	promises map[string][]Entry
	acks     map[uint64]map[string]bool
	next     uint64
	elapsed  int
	silence  int // ticks since a leader was last heard from
	outbox   []Message
}

// Open recovers a node's promises and accepted values from path.
func Open(id string, peers []string, path string) (*Node, error) {
	return OpenOn(disk.OS, id, peers, path)
}

// OpenOn is Open on a given disk.
func OpenOn(d disk.FS, id string, peers []string, path string) (*Node, error) {
	log, records, err := record.OpenOn(d, path)
	if err != nil {
		return nil, err
	}
	n := &Node{id: id, peers: peers, disk: d, path: path, log: log, slots: map[uint64]Entry{}}
	for _, payload := range records {
		var d durable
		if err := gob.NewDecoder(bytes.NewReader(payload)).Decode(&d); err != nil {
			return nil, err
		}
		if d.Promised != nil {
			n.promised = *d.Promised
		}
		if d.Entry != nil {
			n.slots[d.Entry.Slot] = *d.Entry
		}
		if d.Snapshot != nil {
			n.snapshot, n.restore, n.chosen = *d.Snapshot, true, d.Snapshot.Slot
		}
	}
	n.advance()
	return n, nil
}

// Close closes the log.
func (n *Node) Close() error { return n.log.Close() }

// IsLeader reports whether this node has completed phase 1 and not been
// superseded as far as it knows.
func (n *Node) IsLeader() bool { return n.role == leader }

// Leader returns the leader last heard from, or "".
func (n *Node) Leader() string { return n.leader }

// Silence returns the number of ticks since this node last heard from a leader
// in that role, or zero if it leads. A node can be up and no longer lead, so
// this, not whether it is alive, says when someone should campaign.
func (n *Node) Silence() int {
	if n.role == leader {
		return 0
	}
	return n.silence
}

// Messages returns and clears what is waiting to be sent. Loss is safe.
func (n *Node) Messages() []Message {
	if n.failed {
		return nil
	}
	out := n.outbox
	n.outbox = nil
	return out
}

// Chosen returns newly decided entries, in slot order with no gaps. If it
// returns a snapshot, the caller must first replace its state with that.
func (n *Node) Chosen() (*Snapshot, []Entry) {
	if n.failed {
		return nil, nil
	}
	var snapshot *Snapshot
	if n.restore {
		n.restore = false
		if n.applied < n.snapshot.Slot {
			copied := n.snapshot
			snapshot, n.applied = &copied, copied.Slot
		}
	}
	var out []Entry
	for n.applied < n.chosen {
		n.applied++
		out = append(out, n.slots[n.applied])
	}
	return snapshot, out
}

// SnapshotSlot returns the last slot that has been discarded.
func (n *Node) SnapshotSlot() uint64 { return n.snapshot.Slot }

// Compact discards the slots up to slot, which must already have been returned
// by Chosen, keeping data in their place.
func (n *Node) Compact(slot uint64, data []byte) error {
	if slot <= n.snapshot.Slot || slot > n.applied {
		return fmt.Errorf("paxos: cannot compact to slot %d: have %d, applied %d", slot, n.snapshot.Slot, n.applied)
	}
	return n.replace(Snapshot{slot, data})
}

// install adopts another node's snapshot if it is ahead of what this one knows.
func (n *Node) install(s *Snapshot) {
	if s == nil || s.Slot <= n.chosen {
		return
	}
	n.chosen, n.restore = s.Slot, true
	if err := n.replace(*s); err != nil {
		n.fail(err)
		return
	}
	n.advance()
}

// replace rewrites the log, atomically, as the promise, the snapshot and the
// slots after it.
func (n *Node) replace(s Snapshot) error {
	n.snapshot = s
	for slot := range n.slots {
		if slot <= s.Slot {
			delete(n.slots, slot)
		}
	}
	records := []durable{{Promised: &n.promised}, {Snapshot: &s}}
	for _, slot := range slices.Sorted(maps.Keys(n.slots)) {
		e := n.slots[slot]
		records = append(records, durable{Entry: &e})
	}
	var out []byte
	for _, d := range records {
		var buffer bytes.Buffer
		if err := gob.NewEncoder(&buffer).Encode(d); err != nil {
			return err
		}
		out = append(out, record.Encode(buffer.Bytes())...)
	}
	if err := errors.Join(n.log.Close(), record.WriteFileOn(n.disk, n.path, out)); err != nil {
		return err
	}
	log, _, err := record.OpenOn(n.disk, n.path)
	if err == nil {
		n.log = log
	}
	return err
}

// Campaign starts phase 1 with a ballot higher than any seen.
func (n *Node) Campaign() {
	n.role, n.leader = candidate, ""
	n.ballot = Ballot{max(n.promised.Round, n.ballot.Round) + 1, n.id}
	n.promise(n.ballot)
	n.promises = map[string][]Entry{n.id: n.after(n.chosen)}
	n.broadcast(Message{Type: Prepare, Ballot: n.ballot, Slot: n.chosen})
	n.countPromises()
}

// Propose puts a value in the next free slot if this node leads. It is decided
// only when that slot is returned by Chosen with the same value.
func (n *Node) Propose(value []byte) (slot uint64, ok bool) {
	if n.role != leader || n.failed {
		return 0, false
	}
	slot = n.next
	n.next++
	n.propose(slot, value)
	return slot, true
}

// Tick makes a leader send heartbeats and repeat unanswered requests.
func (n *Node) Tick() {
	if n.failed {
		return
	}
	n.elapsed++
	n.silence++
	if n.role != leader || n.elapsed < heartbeatTicks {
		return
	}
	n.elapsed = 0
	n.broadcast(Message{Type: Heartbeat, Ballot: n.ballot, Slot: n.chosen})
	for _, slot := range slices.Sorted(maps.Keys(n.acks)) {
		n.broadcast(Message{Type: Accept, Ballot: n.ballot, Slot: slot, Value: n.slots[slot].Value})
	}
}

// Step processes a message from another member.
func (n *Node) Step(m Message) {
	if n.failed {
		return
	}
	switch m.Type {
	case Prepare:
		if m.Ballot.Less(n.promised) {
			n.send(m.From, Message{Type: Promise, Ballot: n.promised, Reject: true})
			return
		}
		n.defer_(m.Ballot)
		n.promise(m.Ballot)
		reply := Message{Type: Promise, Ballot: m.Ballot, Entries: n.after(m.Slot)}
		if m.Slot < n.snapshot.Slot {
			reply.Snapshot = n.copySnapshot()
		}
		n.send(m.From, reply)
	case Promise:
		if m.Reject {
			n.defer_(m.Ballot)
		} else if n.role == candidate && m.Ballot == n.ballot {
			n.install(m.Snapshot) // those slots are decided: do not reopen them
			n.promises[m.From] = m.Entries
			n.countPromises()
		}
	case Accept:
		if m.Ballot.Less(n.promised) {
			n.send(m.From, Message{Type: Accepted, Ballot: n.promised, Slot: m.Slot, Reject: true})
			return
		}
		n.defer_(m.Ballot)
		n.leader, n.silence = m.From, 0
		n.promise(m.Ballot)
		n.accept(Entry{Slot: m.Slot, Ballot: m.Ballot, Value: m.Value})
		n.send(m.From, Message{Type: Accepted, Ballot: m.Ballot, Slot: m.Slot})
	case Accepted:
		if m.Reject {
			n.defer_(m.Ballot)
		} else if n.role == leader && m.Ballot == n.ballot && n.acks[m.Slot] != nil {
			n.acks[m.Slot][m.From] = true
			n.countAcks(m.Slot)
		}
	case Heartbeat:
		n.onHeartbeat(m)
	case Fetch:
		reply, from := Message{Type: Learn}, m.Slot
		if from < n.snapshot.Slot {
			reply.Snapshot, from = n.copySnapshot(), n.snapshot.Slot
		}
		for slot := from + 1; slot <= n.chosen && len(reply.Entries) < fetchBatch; slot++ {
			reply.Entries = append(reply.Entries, n.slots[slot])
		}
		n.send(m.From, reply)
	case Learn:
		n.install(m.Snapshot)
		for _, e := range m.Entries {
			if e.Slot > n.snapshot.Slot && !n.slots[e.Slot].Chosen {
				n.save(e)
			}
		}
		n.advance()
	}
}

func (n *Node) onHeartbeat(m Message) {
	if m.Ballot.Less(n.promised) {
		n.send(m.From, Message{Type: Accepted, Ballot: n.promised, Reject: true})
		return
	}
	n.defer_(m.Ballot)
	n.leader, n.silence = m.From, 0
	n.promise(m.Ballot)
	for slot := n.chosen + 1; slot <= m.Slot; slot++ {
		// A leader proposes one value per slot, so what we accepted under this
		// ballot is what was chosen. Anything older has to be fetched.
		e, ok := n.slots[slot]
		if !ok || (!e.Chosen && e.Ballot != m.Ballot) {
			break
		}
		e.Chosen = true
		n.save(e)
	}
	n.advance()
	if n.chosen < m.Slot {
		n.send(m.From, Message{Type: Fetch, Slot: n.chosen})
	}
}

// defer_ gives up leading or campaigning on seeing a higher ballot.
func (n *Node) defer_(b Ballot) {
	if n.ballot.Less(b) && n.role != follower {
		n.role, n.leader, n.acks, n.promises = follower, "", nil, nil
	}
	if n.promised.Less(b) {
		n.promise(b)
	}
}

// ANCHOR: promises

func (n *Node) countPromises() {
	if n.role != candidate || !n.isQuorum(len(n.promises)) {
		return
	}
	// For each open slot take the value accepted under the highest ballot, or a
	// chosen one: anything possibly chosen before is thereby proposed again.
	best := map[uint64]Entry{}
	last := n.chosen
	for _, entries := range n.promises {
		for _, e := range entries {
			old, ok := best[e.Slot]
			if !ok || e.Chosen || (!old.Chosen && old.Ballot.Less(e.Ballot)) {
				best[e.Slot] = e
			}
			last = max(last, e.Slot)
		}
	}
	n.role, n.leader, n.acks = leader, n.id, map[uint64]map[string]bool{}
	n.next = last + 1
	for slot := n.chosen + 1; slot <= last; slot++ {
		n.propose(slot, best[slot].Value) // nil, a no-op, fills a gap
	}
	// A fresh leader proposes a no-op so that followers hear from it.
	if n.next == n.chosen+1 {
		n.Propose(nil)
	}
}

// ANCHOR_END: promises

func (n *Node) propose(slot uint64, value []byte) {
	if n.slots[slot].Chosen {
		return
	}
	n.accept(Entry{Slot: slot, Ballot: n.ballot, Value: value})
	n.acks[slot] = map[string]bool{n.id: true}
	n.broadcast(Message{Type: Accept, Ballot: n.ballot, Slot: slot, Value: value})
	n.countAcks(slot)
}

func (n *Node) countAcks(slot uint64) {
	if !n.isQuorum(len(n.acks[slot])) {
		return
	}
	delete(n.acks, slot)
	e := n.slots[slot]
	e.Chosen = true
	n.save(e)
	before := n.chosen
	n.advance()
	if n.chosen > before {
		n.broadcast(Message{Type: Heartbeat, Ballot: n.ballot, Slot: n.chosen})
	}
}

func (n *Node) copySnapshot() *Snapshot {
	copied := n.snapshot
	return &copied
}

func (n *Node) accept(e Entry) {
	// A discarded slot is decided, and any later proposal for it is that value.
	if e.Slot <= n.snapshot.Slot {
		return
	}
	if old, ok := n.slots[e.Slot]; !ok || !old.Chosen {
		n.save(e)
	}
}

// after returns everything known about slots later than slot.
func (n *Node) after(slot uint64) []Entry {
	var out []Entry
	for s, e := range n.slots {
		if s > slot {
			out = append(out, e)
		}
	}
	return out
}

func (n *Node) advance() {
	for n.slots[n.chosen+1].Chosen {
		n.chosen++
	}
}

func (n *Node) isQuorum(count int) bool { return count > (len(n.peers)+1)/2 }

func (n *Node) send(to string, m Message) {
	m.From, m.To = n.id, to
	n.outbox = append(n.outbox, m)
}

func (n *Node) broadcast(m Message) {
	for _, peer := range n.peers {
		n.send(peer, m)
	}
}

// promise and save must be on disk before any reply leaves, which holds because
// replies are only collected after Step returns.
func (n *Node) promise(b Ballot) {
	if n.promised != b {
		n.promised = b
		n.persist(durable{Promised: &b})
	}
}

func (n *Node) save(e Entry) {
	n.slots[e.Slot] = e
	n.persist(durable{Entry: &e})
}

func (n *Node) persist(d durable) {
	var buffer bytes.Buffer
	err := gob.NewEncoder(&buffer).Encode(d)
	if err == nil {
		err = n.log.Append(buffer.Bytes())
	}
	if err != nil {
		n.fail(err)
	}
}

// fail gives up: carrying on could break a promise never written down.
func (n *Node) fail(err error) {
	switch {
	case n.Fatal == nil:
		panic(fmt.Sprintf("paxos %s: storage failed: %v", n.id, err))
	case !n.failed:
		n.failed = true
		n.Fatal(err)
	}
}
