package mqops

import (
	"context"
	"sync/atomic"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/backoff"
	"github.com/muratcanozdemir/data_structures/capstone/broker"
	"github.com/muratcanozdemir/data_structures/capstone/mq"
)

// onward is a message to be sent as it is to another topic.
func onward(topic string, m broker.Message) broker.Outgoing {
	return broker.Outgoing{Topic: topic, Key: m.Key, Value: m.Value, Headers: m.Headers}
}

// ANCHOR: tap

// Tap is a handler that moves each message to the topic it was meant for and
// puts a copy on another, in one transaction: the copy is neither lost nor made
// twice. Those who read the first topic are moved to read the second, to.
func Tap(to, copies string) mq.Handler {
	return func(_ context.Context, m broker.Message) ([]broker.Outgoing, error) {
		return []broker.Outgoing{onward(to, m), onward(copies, m)}, nil
	}
}

// ANCHOR_END: tap

// The values of a switch's control topic.
const (
	On  = "on"
	Off = "off"
)

// Switch is turned by messages on a control topic of one partition, so that
// every program that follows it turns together, and a new one learns where it
// stands.
type Switch struct {
	on   atomic.Bool
	next uint64 // the first control message not yet seen
}

// On reports where the switch stood at the last Read.
func (s *Switch) On() bool { return s.on.Load() }

// Read takes in what is new on the control topic. Only one goroutine at a time
// may call it.
func (s *Switch) Read(ctx context.Context, client *mq.Client, control string) error {
	for {
		messages, err := client.Fetch(ctx, control, 0, s.next, 100, false)
		if err != nil || len(messages) == 0 {
			return err
		}
		for _, m := range messages {
			switch m.Value {
			case On:
				s.on.Store(true)
			case Off:
				s.on.Store(false)
			}
			s.next = m.Offset + 1
		}
	}
}

// Follow reads the control topic every so often until the context ends.
func (s *Switch) Follow(ctx context.Context, client *mq.Client, control string, every time.Duration) {
	for {
		// An error leaves the switch where it is until the next look.
		_ = s.Read(ctx, client, control)
		if backoff.Sleep(ctx, every) != nil {
			return
		}
	}
}

// ANCHOR: detour

// Detour is a handler that moves messages to one topic, or while the switch is
// on, to another that leads through checks or tracing and back.
func Detour(s *Switch, direct, detour string) mq.Handler {
	return func(_ context.Context, m broker.Message) ([]broker.Outgoing, error) {
		if s.On() {
			return []broker.Outgoing{onward(detour, m)}, nil
		}
		return []broker.Outgoing{onward(direct, m)}, nil
	}
}

// ANCHOR_END: detour

// Purge removes every message there is in a topic of so many partitions, and
// returns how many that was. Messages sent while it runs may stay.
func Purge(ctx context.Context, client *mq.Client, topic string, partitions int) (removed int, err error) {
	for p := range partitions {
		purged, err := client.Purge(ctx, topic, p, nil)
		if err != nil {
			return removed, err
		}
		removed += purged.Messages
	}
	return removed, nil
}
