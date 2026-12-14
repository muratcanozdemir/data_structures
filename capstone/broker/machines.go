package broker

import (
	"bytes"
	"crypto/sha256"
	"encoding/gob"
	"fmt"
	"maps"
	"slices"
	"time"
)

// Message is one record in a partition.
type Message struct {
	Offset uint64 `json:"offset"`
	Key    string `json:"key"`
	Value  string `json:"value"`
}

type produce struct {
	Producer   string
	Seq        uint64
	Key, Value string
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
	Sum         [sha256.Size]byte // of the key and value
}

// partitionState is replicated by one Raft group.
type partitionState struct {
	Base      uint64 // offset of Messages[0]
	Messages  []Message
	Producers map[string]lastWrite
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
	if err := decode(command, &c); err != nil {
		return nil, err
	}
	sum := sha256.Sum256(fmt.Appendf(nil, "%d:%s%s", len(c.Key), c.Key, c.Value))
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
	p.state.Messages = append(p.state.Messages, Message{offset, c.Key, c.Value})
	if drop := len(p.state.Messages) - p.retention; drop > 0 {
		// The next reallocation by append frees what is cut off here.
		p.state.Messages = p.state.Messages[drop:]
		p.state.Base += uint64(drop)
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

// read returns up to limit messages from offset, or from the oldest retained.
func (p *partition) read(offset uint64, limit int) []Message {
	start := int(max(offset, p.state.Base) - p.state.Base)
	if start >= len(p.state.Messages) {
		return []Message{}
	}
	return slices.Clone(p.state.Messages[start:min(start+limit, len(p.state.Messages))])
}

func (p *partition) Applied() uint64           { return p.applied }
func (p *partition) Close() error              { return nil }
func (p *partition) Snapshot() ([]byte, error) { return encode(p.state) }

func (p *partition) Restore(index uint64, snapshot []byte) error {
	if index <= p.applied {
		return nil
	}
	state := partitionState{}
	if err := decode(snapshot, &state); err != nil {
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
	Op         string // join, leave or commit
	Group      string // consumer group and topic
	Member     string
	Lapsed     []lapse // members of this group silent for a whole session
	Generation uint64
	Partition  int
	Partitions int // of the topic
	Offset     uint64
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
	if err := decode(command, &c); err != nil {
		return nil, err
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
func (m *coordinator) Snapshot() ([]byte, error) { return encode(m.state) }

func (m *coordinator) Restore(index uint64, snapshot []byte) error {
	if index <= m.applied {
		return nil
	}
	state := metaState{}
	if err := decode(snapshot, &state); err != nil {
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

func encode(value any) ([]byte, error) {
	var buffer bytes.Buffer
	err := gob.NewEncoder(&buffer).Encode(value)
	return buffer.Bytes(), err
}

func decode(data []byte, into any) error { return gob.NewDecoder(bytes.NewReader(data)).Decode(into) }
