package broker

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/gobs"
)

// Message is one record in a partition.
type Message struct {
	Offset uint64 `json:"offset"`
	Key    string `json:"key"`
	Value  string `json:"value"`
	// Headers say things about the message that are not part of its value.
	Headers map[string]string `json:"headers,omitempty"`
	// Expires is when the message stops being worth delivering, in Unix
	// milliseconds. Zero means never.
	Expires int64 `json:"expires_ms,omitempty"`
}

// FormatHeader names the header that says which format, and which version of
// it, the value is in, such as "event/1", so that a reader can refuse what it
// does not understand instead of misreading it.
const FormatHeader = "format"

// Expired reports whether the message's time to live had run out at now.
func (m Message) Expired(now time.Time) bool {
	return m.Expires != 0 && now.UnixMilli() >= m.Expires
}

const (
	maxHeaders     = 32
	maxHeaderBytes = 4 << 10
	maxTTL         = int64(10 * 365 * 24 * time.Hour / time.Millisecond)
)

// checkExtras says what is wrong with a message's headers or time to live.
func checkExtras(headers map[string]string, ttl int64) error {
	count, size := 0, 0
	for name, value := range headers {
		switch {
		case name == "":
			return errors.New("a header needs a name")
		case name == ReasonHeader || name == OriginHeader:
			if len(value) > maxMoveHeader {
				return fmt.Errorf("header %s is at most %d bytes", name, maxMoveHeader)
			}
		default:
			count++
			size += len(name) + len(value)
		}
	}
	if count > maxHeaders || size > maxHeaderBytes {
		return fmt.Errorf("at most %d headers of %d bytes together", maxHeaders, maxHeaderBytes)
	}
	if ttl < 0 || ttl > maxTTL {
		return fmt.Errorf("ttl_ms must be from 0 to %d", maxTTL)
	}
	return nil
}

type produce struct {
	Producer   string
	Seq        uint64
	Key, Value string
	Headers    map[string]string
	TTL        int64 // milliseconds; zero means the message never expires
	// At is the leader's time when it took the message, in Unix milliseconds. It
	// is part of the command so that every replica works out the same expiry.
	At int64
	// Sweep, if set, makes this not a message but a step in moving expired ones.
	Sweep *sweep
	// Purge, if set, makes this not a message but the removal of old ones.
	Purge *purge
}

// sum identifies what a producer sent, so that a retry can be told from a
// different message under a reused number. At is left out: the leader stamps a
// retry anew.
func (c produce) sum() [sha256.Size]byte {
	data := fmt.Appendf(nil, "%d:%s%s", len(c.Key), c.Key, c.Value)
	if len(c.Headers) > 0 || c.TTL > 0 {
		// The other form starts with a digit, so the two cannot be confused.
		// Printing a map sorts it.
		data = fmt.Appendf(nil, "x%d:%q:%d:%s%s", c.TTL, c.Headers, len(c.Key), c.Key, c.Value)
	}
	return sha256.Sum256(data)
}

// Receipt says where a message was stored.
type Receipt struct {
	Partition int    `json:"partition"`
	Offset    uint64 `json:"offset"`
	Duplicate bool   `json:"duplicate"`
	stale     bool
}

type lastWrite struct {
	Seq, Offset uint64
	Sum         [sha256.Size]byte // of what was sent
}

// partitionState is replicated by one Raft group.
type partitionState struct {
	Base      uint64 // offset of Messages[0]
	Messages  []Message
	Producers map[string]lastWrite
	// Buried are the retained offsets already put aside as dead letters, Dying
	// those not yet known to be stored, and Dead how many there have been.
	Buried map[uint64]bool
	Dying  []deadLetter
	Dead   uint64
}

// partition is a Machine held in memory and rebuilt from its Raft log.
type partition struct {
	state     partitionState
	applied   uint64
	retention int
}

func newPartition(retention int) *partition {
	return &partition{state: partitionState{Producers: map[string]lastWrite{}}, retention: retention}
}

// ANCHOR: apply

func (p *partition) Apply(index uint64, command []byte) (any, error) {
	p.applied = index
	if len(command) == 0 {
		return nil, nil
	}
	var c produce
	if err := gobs.Decode(command, &c); err != nil {
		return nil, err
	}
	if c.Purge != nil {
		return p.purge(*c.Purge), nil
	}
	if c.Sweep != nil {
		p.sweep(*c.Sweep, c.At)
		return nil, nil
	}
	sum := c.sum()
	if c.Producer != "" {
		// A retry of the last write gets the original answer back. The same
		// number on a different message is a mistake, such as a producer that
		// restarted its count, and must not pass for stored.
		if last, ok := p.state.Producers[c.Producer]; ok && c.Seq <= last.Seq {
			retry := c.Seq == last.Seq && sum == last.Sum
			return Receipt{Offset: last.Offset, Duplicate: retry, stale: !retry}, nil
		}
	}
	offset := p.state.Base + uint64(len(p.state.Messages))
	message := Message{Offset: offset, Key: c.Key, Value: c.Value, Headers: c.Headers}
	if c.TTL > 0 {
		message.Expires = c.At + c.TTL
	}
	p.state.Messages = append(p.state.Messages, message)
	if drop := len(p.state.Messages) - p.retention; drop > 0 {
		p.drop(drop)
	}
	if c.Producer != "" {
		p.state.Producers[c.Producer] = lastWrite{c.Seq, offset, sum}
	}
	// Once a producer's last message has been trimmed, forget it too, so that
	// memory stays bounded. Sweeping once per retention window keeps it cheap.
	if offset%uint64(p.retention) == 0 {
		maps.DeleteFunc(p.state.Producers, func(_ string, w lastWrite) bool { return w.Offset < p.state.Base })
	}
	return Receipt{Offset: offset}, nil
}

// ANCHOR_END: apply

// drop removes the oldest n messages.
func (p *partition) drop(n int) {
	for _, m := range p.state.Messages[:n] {
		delete(p.state.Buried, m.Offset)
	}
	// The next reallocation by append frees what is cut off here.
	p.state.Messages = p.state.Messages[n:]
	p.state.Base += uint64(n)
}

// read returns up to limit messages from offset, or from the oldest retained,
// leaving out those keep refuses. It looks past them for more, so that a run of
// refused messages cannot make the log seem to end there. A nil keep takes all.
func (p *partition) read(offset uint64, limit int, keep func(Message) bool) []Message {
	out := []Message{}
	start := int(max(offset, p.state.Base) - p.state.Base)
	for i := start; i < len(p.state.Messages) && len(out) < limit; i++ {
		if keep == nil || keep(p.state.Messages[i]) {
			out = append(out, p.state.Messages[i])
		}
	}
	return out
}

func (p *partition) Applied() uint64           { return p.applied }
func (p *partition) Close() error              { return nil }
func (p *partition) Snapshot() ([]byte, error) { return gobs.Encode(p.state) }

func (p *partition) Restore(index uint64, snapshot []byte) error {
	if index <= p.applied {
		return nil
	}
	state := partitionState{}
	if err := gobs.Decode(snapshot, &state); err != nil {
		return err
	}
	if state.Producers == nil {
		state.Producers = map[string]lastWrite{}
	}
	p.state, p.applied = state, index
	return nil
}

// Consumer groups.

// lapse names a member by the log entry that last heard from it, so that it
// cannot drop one that has been heard from since.
type lapse struct {
	Member string
	Joined uint64
}

type groupCommand struct {
	Op         string // join, leave, commit, transact or relayed
	Group      string // consumer group and topic
	Member     string
	Lapsed     []lapse // members of this group silent for a whole session
	Generation uint64
	Partition  int
	Partitions int // of the topic
	Offset     uint64
	// Of a transaction, and of marking off what has been passed on.
	Transaction *Transaction
	Relayed     uint64
}

// Assignment is what a member should consume. Generation changes whenever the
// membership does, and commits made under an older one are refused.
type Assignment struct {
	Generation uint64 `json:"generation"`
	Partitions []int  `json:"partitions"`
	ok         bool
}

type consumerGroup struct {
	Joined     map[string]uint64 // the members: the log entry of each one's last join
	Generation uint64
	Offsets    map[int]uint64
}

type metaState struct {
	Groups map[string]*consumerGroup
	// The outbox holds the messages of committed transactions until they are in
	// their partitions, numbered by Queued. Senders are the last numbers of
	// those that send transactions without reading.
	Outbox  []queued
	Queued  uint64
	Senders map[string]uint64
}

// coordinator is the Machine that tracks consumer groups.
type coordinator struct {
	state   metaState
	applied uint64
	session time.Duration // silence after which a member is dropped
	now     func() time.Duration
	heard   map[[2]string]time.Duration // group and member -> when this node applied its join
}

func newCoordinator(session time.Duration, now func() time.Duration) *coordinator {
	return &coordinator{state: metaState{Groups: map[string]*consumerGroup{}}, session: session,
		now: now, heard: map[[2]string]time.Duration{}}
}

// lapsed lists the members of a group that have been silent for a whole session
// on this node's clock, counted from when it applied their last join.
func (m *coordinator) lapsed(group string) []lapse {
	var out []lapse
	if g := m.state.Groups[group]; g != nil {
		for _, member := range slices.Sorted(maps.Keys(g.Joined)) {
			if m.now()-m.heard[[2]string{group, member}] >= m.session {
				out = append(out, lapse{member, g.Joined[member]})
			}
		}
	}
	return out
}

// assigned gives each member every len(members)-th partition.
func assigned(g *consumerGroup, member string, partitions int) []int {
	members := slices.Sorted(maps.Keys(g.Joined))
	out := []int{}
	for p := range partitions {
		if len(members) > 0 && members[p%len(members)] == member {
			out = append(out, p)
		}
	}
	return out
}

func (m *coordinator) Apply(index uint64, command []byte) (any, error) {
	m.applied = index
	if len(command) == 0 {
		return nil, nil
	}
	var c groupCommand
	if err := gobs.Decode(command, &c); err != nil {
		return nil, err
	}
	switch {
	case c.Op == "relayed":
		for len(m.state.Outbox) > 0 && m.state.Outbox[0].Number <= c.Relayed {
			m.state.Outbox = m.state.Outbox[1:]
		}
		return nil, nil
	case c.Op == "transact" && c.Group == "":
		return m.transact(*c.Transaction, nil, 0), nil
	}
	g := m.state.Groups[c.Group]
	if g == nil {
		g = &consumerGroup{Joined: map[string]uint64{}, Offsets: map[int]uint64{}}
		m.state.Groups[c.Group] = g
	}
	changed := false
	for _, l := range c.Lapsed {
		if joined, ok := g.Joined[l.Member]; ok && joined == l.Joined {
			delete(g.Joined, l.Member)
			delete(m.heard, [2]string{c.Group, l.Member})
			changed = true
		}
	}
	_, known := g.Joined[c.Member]
	switch c.Op {
	case "join":
		g.Joined[c.Member] = index
		m.heard[[2]string{c.Group, c.Member}] = m.now()
		changed = changed || !known
	case "leave":
		delete(g.Joined, c.Member)
		delete(m.heard, [2]string{c.Group, c.Member})
		changed = changed || known
	}
	if changed {
		g.Generation++
	}
	if c.Op == "transact" {
		return m.transact(*c.Transaction, g, c.Partitions), nil
	}
	result := Assignment{Generation: g.Generation, Partitions: assigned(g, c.Member, c.Partitions), ok: true}
	if c.Op == "commit" {
		// A member that was replaced must not move the group's offset.
		result.ok = c.Generation == g.Generation && slices.Contains(result.Partitions, c.Partition)
		if result.ok {
			g.Offsets[c.Partition] = c.Offset
		}
	}
	return result, nil
}

func (m *coordinator) Applied() uint64           { return m.applied }
func (m *coordinator) Close() error              { return nil }
func (m *coordinator) Snapshot() ([]byte, error) { return gobs.Encode(m.state) }

func (m *coordinator) Restore(index uint64, snapshot []byte) error {
	if index <= m.applied {
		return nil
	}
	state := metaState{}
	if err := gobs.Decode(snapshot, &state); err != nil {
		return err
	}
	if state.Groups == nil {
		state.Groups = map[string]*consumerGroup{}
	}
	m.heard = map[[2]string]time.Duration{}
	for name, g := range state.Groups { // gob leaves empty maps nil
		if g.Joined == nil {
			g.Joined = map[string]uint64{}
		}
		for member := range g.Joined { // how long each has been silent is not known
			m.heard[[2]string{name, member}] = m.now()
		}
		if g.Offsets == nil {
			g.Offsets = map[int]uint64{}
		}
	}
	m.state, m.applied = state, index
	return nil
}
