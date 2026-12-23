package connect

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/broker"
	"github.com/muratcanozdemir/data_structures/capstone/mq"
)

// BridgedHeader names the cluster a message was copied from.
const BridgedHeader = "bridged-from"

// Bridge copies a topic of one broker cluster to a topic of another.
type Bridge struct {
	From, To *mq.Client
	// The clusters' names, for the header that stops two bridges, one each
	// way, from passing a message to and fro.
	FromName, ToName string
	Topic, Into      string
	// Member names this copy of the bridge. Copies share the partitions.
	Member string
}

func (b Bridge) group() string { return "bridge-" + b.ToName + "-" + b.Into }

// ANCHOR: bridge

// Step copies what is new, and returns how many messages it passed. A message
// is numbered by its place in the source, so one copied again after a stop, or
// by another copy of the bridge, is stored once. The source is committed only
// when the copies are stored.
func (b Bridge) Step(ctx context.Context) (n int, err error) {
	if b.From == nil || b.To == nil || b.FromName == "" || b.ToName == "" || b.Topic == "" || b.Into == "" || b.Member == "" {
		return 0, errors.New("connect: a bridge needs both clusters, their names, both topics and a member")
	}
	assignment, err := b.From.Join(ctx, b.group(), b.Topic, b.Member)
	if err != nil {
		return 0, err
	}
	offsets, err := b.From.Offsets(ctx, b.group(), b.Topic)
	if err != nil {
		return 0, err
	}
	for _, partition := range assignment.Partitions {
		messages, err := b.From.Fetch(ctx, b.Topic, partition, offsets[partition], 100, false)
		if err != nil {
			return n, err
		}
		if len(messages) == 0 {
			continue
		}
		for _, m := range messages {
			// What came from the other side does not go back.
			if m.Headers[BridgedHeader] == b.ToName {
				continue
			}
			if err := b.copy(ctx, partition, m); err != nil {
				return n, err
			}
			n++
			moved.Inc("bridged")
		}
		if _, err := b.From.Commit(ctx, broker.Transaction{Group: b.group(), Topic: b.Topic, Member: b.Member,
			Generation: assignment.Generation,
			Offsets:    map[int]uint64{partition: messages[len(messages)-1].Offset + 1}}); err != nil {
			return n, err
		}
	}
	return n, nil
}

// ANCHOR_END: bridge

func (b Bridge) copy(ctx context.Context, partition int, m broker.Message) error {
	headers := maps.Clone(m.Headers)
	if headers == nil {
		headers = map[string]string{}
	}
	headers[BridgedHeader] = b.FromName
	p := mq.Publication{Producer: fmt.Sprintf("bridge/%s/%s/%d", b.FromName, b.Topic, partition), Seq: m.Offset + 1,
		Key: m.Key, Value: m.Value, Headers: headers}
	if m.Expires != 0 {
		p.TTL = max(1, m.Expires-time.Now().UnixMilli()) // what is left of it
	}
	if _, err := b.To.Produce(ctx, b.Into, p); err != nil && !mq.Conflict(err) {
		return err
	}
	return nil
}
