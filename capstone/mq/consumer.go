package mq

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"log"
	"maps"
	"sync"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/backoff"
	"github.com/muratcanozdemir/data_structures/capstone/broker"
)

// Handler does what a message asks, and returns what to send in answer. It may
// be called again with the same message, so what it does beyond returning must
// bear being done twice. Several workers call it at once.
type Handler func(context.Context, broker.Message) ([]broker.Outgoing, error)

// ErrInvalid, when a Handler's error wraps it, means that no attempt will
// succeed, so none is made again.
var ErrInvalid = errors.New("mq: invalid message")

// ConsumerConfig says what to read and how. Group, Topic and Member must be set.
type ConsumerConfig struct {
	Group  string
	Topic  string
	Member string // of the group: no two consumers may share one
	// Select chooses the messages this group wants; the rest are passed over,
	// and not offered to it again. Nil takes all.
	Select func(broker.Message) bool
	// Workers handle the messages of a round at once. Messages with the same
	// key go to the same worker, in order. One, if not set.
	Workers int
	Max     int // messages taken from a partition in a round; 100 if not set
	// Attempts is how often a message is tried before it is given up on; 3 if
	// not set.
	Attempts int
	// DeadLetter is the topic for messages that could not be handled, and
	// Invalid that for those no attempt would handle. Empty Invalid means the
	// same as DeadLetter. With neither, such a message stops the consumer at
	// it, to be tried again in the next round.
	DeadLetter, Invalid string
	// Poll is how long Run waits after a round with nothing to do, and
	// Backoff the longest it waits after rounds that keep failing.
	Poll, Backoff time.Duration
}

// Consumer is not safe for concurrent use.
type Consumer struct {
	client *Client
	config ConsumerConfig
}

// Consumer returns a consumer. It joins its group with the first round.
func (c *Client) Consumer(config ConsumerConfig) (*Consumer, error) {
	if config.Group == "" || config.Topic == "" || config.Member == "" {
		return nil, errors.New("mq: a consumer needs a group, a topic and a member")
	}
	config.Workers = max(config.Workers, 1)
	if config.Max <= 0 {
		config.Max = 100
	}
	if config.Attempts <= 0 {
		config.Attempts = 3
	}
	if config.Invalid == "" {
		config.Invalid = config.DeadLetter
	}
	if config.Poll <= 0 {
		config.Poll = 100 * time.Millisecond
	}
	if config.Backoff <= 0 {
		config.Backoff = 5 * time.Second
	}
	return &Consumer{client: c, config: config}, nil
}

// ANCHOR: poll

// Poll does one round: it joins the group, reads each partition it has been
// given, handles the messages, and commits each partition's place together
// with what was sent in answer. It returns how many messages it committed.
func (c *Consumer) Poll(ctx context.Context, handle Handler) (n int, err error) {
	defer polls.Time()(&err)
	assignment, err := c.client.Join(ctx, c.config.Group, c.config.Topic, c.config.Member)
	if err != nil {
		return 0, err
	}
	offsets, err := c.client.Offsets(ctx, c.config.Group, c.config.Topic)
	if err != nil {
		return 0, err
	}
	for _, partition := range assignment.Partitions {
		messages, err := c.client.Fetch(ctx, c.config.Topic, partition, offsets[partition], c.config.Max, false)
		if err != nil {
			return n, err
		}
		if len(messages) == 0 {
			continue
		}
		// The messages sent must fit one transaction, so a round may stop short.
		done, out, failure := c.dispatch(ctx, partition, messages, handle)
		if done > 0 {
			t := broker.Transaction{Group: c.config.Group, Topic: c.config.Topic, Member: c.config.Member,
				Generation: assignment.Generation, Messages: out,
				Offsets: map[int]uint64{partition: messages[done-1].Offset + 1}}
			if _, err := c.client.Commit(ctx, t); err != nil {
				return n, errors.Join(failure, err)
			}
			n += done
		}
		if failure != nil {
			return n, failure
		}
	}
	return n, nil
}

// ANCHOR_END: poll

// Run polls until the context ends. A round that fails is logged and tried
// again, waiting longer each time.
func (c *Consumer) Run(ctx context.Context, handle Handler) {
	said, failures, wait := "", 0, time.Duration(0)
	for backoff.Sleep(ctx, wait) == nil {
		n, err := c.Poll(ctx, handle)
		switch {
		case err != nil && n == 0:
			failures++
			wait = backoff.Delay(failures, 2*c.config.Poll, max(c.config.Backoff, c.config.Poll))
		case n == 0:
			failures, wait = 0, c.config.Poll
		default:
			failures, wait = 0, 0
		}
		if err != nil && ctx.Err() == nil && err.Error() != said {
			said = err.Error()
			log.Print(err)
		} else if err == nil {
			said = ""
		}
	}
}

// Close leaves the group, so that its partitions are handed out at once.
func (c *Consumer) Close(ctx context.Context) error {
	return c.client.Leave(ctx, c.config.Group, c.config.Topic, c.config.Member)
}

type result struct {
	out []broker.Outgoing
	err error
}

// dispatch hands the messages to the workers and gathers what they return. It
// reports how many of the messages, from the first, are dealt with, what to
// send for those, and why it stopped if not at the end.
func (c *Consumer) dispatch(ctx context.Context, partition int, messages []broker.Message, handle Handler) (int, []broker.Outgoing, error) {
	queues := make([][]int, c.config.Workers)
	results := make([]result, len(messages))
	for i, m := range messages {
		if c.config.Select != nil && !c.config.Select(m) {
			continue
		}
		hash := fnv.New32a()
		hash.Write([]byte(m.Key))
		w := hash.Sum32() % uint32(len(queues))
		queues[w] = append(queues[w], i)
	}
	var workers sync.WaitGroup
	for _, queue := range queues {
		workers.Add(1)
		go func() {
			defer workers.Done()
			failed := map[string]bool{}
			for _, i := range queue {
				// What follows a failure under the same key waits for it.
				if failed[messages[i].Key] {
					results[i].err = errors.New("mq: an earlier message with this key failed")
					continue
				}
				results[i] = c.attempt(ctx, partition, messages[i], handle)
				failed[messages[i].Key] = results[i].err != nil
			}
		}()
	}
	workers.Wait()
	var out []broker.Outgoing
	for i, r := range results {
		if r.err != nil {
			return i, out, r.err
		}
		if len(out)+len(r.out) > maxSent {
			if i == 0 {
				return 0, nil, fmt.Errorf("mq: handling one message sends %d, more than the %d a transaction holds", len(r.out), maxSent)
			}
			return i, out, nil
		}
		out = append(out, r.out...)
	}
	return len(messages), out, nil
}

// maxSent is how many messages the broker takes in one transaction.
const maxSent = 500

// attempt handles one message, trying again if it fails. One that is given up
// on becomes a message to the channel for those.
func (c *Consumer) attempt(ctx context.Context, partition int, m broker.Message, handle Handler) result {
	var out []broker.Outgoing
	var err error
	for try := 1; ; try++ {
		if out, err = handle(ctx, m); err == nil {
			handled.Inc("ok")
			return result{out: out}
		}
		if errors.Is(err, ErrInvalid) || errors.Is(err, ErrFormat) || try >= c.config.Attempts ||
			backoff.Sleep(ctx, backoff.Delay(try, time.Millisecond, 100*time.Millisecond)) != nil {
			break
		}
	}
	topic := c.config.DeadLetter
	if errors.Is(err, ErrInvalid) || errors.Is(err, ErrFormat) {
		topic = c.config.Invalid
	}
	// A consumer that is stopping has not found the message wanting.
	if topic == "" || ctx.Err() != nil {
		handled.Inc("failed")
		return result{err: fmt.Errorf("mq: %s/%d/%d: %w", c.config.Topic, partition, m.Offset, err)}
	}
	headers := maps.Clone(m.Headers)
	if headers == nil {
		headers = map[string]string{}
	}
	reason := err.Error()
	headers[broker.ReasonHeader] = reason[:min(len(reason), 200)]
	headers[broker.OriginHeader] = fmt.Sprintf("%s/%d/%d", c.config.Topic, partition, m.Offset)
	handled.Inc("given_up")
	return result{out: []broker.Outgoing{{Topic: topic, Key: m.Key, Value: m.Value, Headers: headers}}}
}
