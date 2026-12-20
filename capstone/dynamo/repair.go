package dynamo

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/muratcanozdemir/data_structures/capstone/gobs"
	"github.com/muratcanozdemir/data_structures/capstone/lsm"
)

// PendingHints counts the records still waiting to reach their replica.
func (n *Node) PendingHints() (int, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	return len(n.hints), nil
}

// DeliverHints passes held records on to their intended replicas.
func (n *Node) DeliverHints() {
	n.mu.Lock()
	held := slices.Sorted(maps.Keys(n.hints))
	n.mu.Unlock()
	for _, stored := range held {
		rest := strings.TrimPrefix(stored, hintPrefix)
		target, key, _ := strings.Cut(rest, "/")
		n.mu.Lock()
		record, err := n.load(stored)
		n.mu.Unlock()
		if err != nil || n.sendRecord(target, key, record, "") != nil {
			continue
		}
		n.mu.Lock()
		// Drop the hint unless it changed while it was being sent.
		if current, err := n.load(stored); err == nil && current.digest() == record.digest() {
			if n.db.Write(lsm.Op{Key: stored, Delete: true}) == nil {
				delete(n.hints, stored)
			}
		}
		n.mu.Unlock()
	}
}

// Sync is one round of anti-entropy with peer: range-based set reconciliation of
// the keys both hold, exchanging the records that differ.
func (n *Node) Sync(peer string) (err error) {
	defer syncs.Time()(&err)
	n.mu.Lock()
	set := n.shared[peer]
	var message syncMessage
	if set != nil {
		message = syncMessage{From: n.id, Ranges: set.Start()}
	}
	n.mu.Unlock()
	if set == nil {
		return fmt.Errorf("%q is not a peer", peer)
	}
	for range maxTurns {
		var reply syncMessage
		if err := n.call(peer, "/internal/sync", message, &reply); err != nil {
			return err
		}
		var err error
		if message, err = n.answer(peer, reply); err != nil || message.empty() {
			return err
		}
	}
	return nil // concurrent writes can keep a round going; the next one goes on
}

// answer takes in one message from peer and returns what to say back. Both sides
// of a round use it.
func (n *Node) answer(peer string, m syncMessage) (syncMessage, error) {
	out := syncMessage{From: n.id}
	records := map[string]Record{}
	size := 0
	add := func(key string, r Record) {
		if size < maxBatch {
			records[key], size = r, size+len(key)+r.size()
		}
	}
	incoming := map[string]Record{}
	if len(m.Records) > 0 {
		if err := gobs.Decode(m.Records, &incoming); err != nil {
			return out, err
		}
	}
	// In order, so that the same message does the same things to the disk.
	for _, key := range slices.Sorted(maps.Keys(incoming)) {
		theirs := incoming[key]
		merged, err := n.update(dataPrefix+key, func(old Record) Record { return Merge(old, theirs) })
		if err != nil {
			return out, err
		}
		if merged.digest() != theirs.digest() {
			add(key, merged) // the sender is behind
		}
	}

	n.mu.Lock()
	defer n.mu.Unlock()
	set := n.shared[peer]
	if set == nil {
		return out, fmt.Errorf("%q is not a peer", peer)
	}
	ranges, send, want := set.Answer(m.Ranges[:min(len(m.Ranges), maxRanges)])
	out.Ranges, out.Want = ranges, want
	for _, key := range slices.Concat(send, m.Want) {
		if size >= maxBatch {
			break
		}
		record, err := n.load(dataPrefix + key)
		if err != nil {
			return out, err
		}
		add(key, record)
	}
	var err error
	if len(records) > 0 {
		out.Records, err = gobs.Encode(records)
	}
	return out, err
}
