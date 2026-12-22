package mq

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sync"
	"sync/atomic"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/backoff"
	"github.com/muratcanozdemir/data_structures/capstone/broker"
	"github.com/muratcanozdemir/data_structures/capstone/jsonhttp"
	"github.com/muratcanozdemir/data_structures/capstone/telemetry"
)

// Options tune a client. Zero values select the defaults.
type Options struct {
	Timeout   time.Duration // for one request
	Transport http.RoundTripper
}

// Client is safe for concurrent use.
type Client struct {
	brokers []string
	http    *http.Client
	node    atomic.Uint32 // which to ask next
}

// New returns a client of the broker whose nodes are at these addresses.
func New(brokers []string, options Options) (*Client, error) {
	if len(brokers) == 0 {
		return nil, errors.New("mq: need the address of a broker")
	}
	if options.Timeout <= 0 {
		options.Timeout = 5 * time.Second
	}
	return &Client{brokers: brokers,
		http: &http.Client{Transport: telemetry.Transport(options.Transport), Timeout: options.Timeout}}, nil
}

// address is the node to ask now.
func (c *Client) address() string {
	return c.brokers[int(c.node.Load())%len(c.brokers)]
}

// failed moves on to the next node, unless the error is the cluster's answer
// and every node would give it.
func (c *Client) failed(err error) {
	var refused *jsonhttp.Error
	if err != nil && !(errors.As(err, &refused) && refused.Code/100 == 4) {
		c.node.Add(1)
	}
}

// call sends one request to one node, once.
func (c *Client) call(ctx context.Context, method, path string, in, out any) error {
	err := jsonhttp.Call(ctx, c.http, method, "http://"+c.address()+path, in, out, 0)
	c.failed(err)
	return err
}

// Refused reports whether the broker answered that it will not do what was
// asked, rather than failing to: asking again would be refused again.
func Refused(err error) bool {
	var answer *jsonhttp.Error
	return errors.As(err, &answer) && answer.Code/100 == 4 && answer.Code != http.StatusTooManyRequests
}

// Conflict reports whether the broker refused because what was sent is out of
// date: a sequence number used before, or a group that has changed.
func Conflict(err error) bool {
	var answer *jsonhttp.Error
	return errors.As(err, &answer) && answer.Code == http.StatusConflict
}

// retry calls f until it succeeds, is refused, or ctx ends.
func retry(ctx context.Context, f func() error) error {
	for failures := 1; ; failures++ {
		err := f()
		if err == nil || Refused(err) {
			return err
		}
		if stopped := backoff.Sleep(ctx, backoff.Delay(failures, 20*time.Millisecond, time.Second)); stopped != nil {
			return fmt.Errorf("mq: %w, the last attempt: %w", stopped, err)
		}
	}
}

// Publication is a message to be produced. A Producer and a Seq that rises make
// a retry safe: the broker stores it once. Partition, if set, overrides the
// choice the key would make.
type Publication struct {
	Producer  string            `json:"producer,omitempty"`
	Seq       uint64            `json:"seq,omitempty"`
	Key       string            `json:"key"`
	Value     string            `json:"value"`
	Headers   map[string]string `json:"headers,omitempty"`
	TTL       int64             `json:"ttl_ms,omitempty"`
	Partition *int              `json:"partition,omitempty"`
}

// Produce sends a message to one node, once. Without a Producer, calling it
// again after an error may store the message twice.
func (c *Client) Produce(ctx context.Context, topic string, p Publication) (broker.Receipt, error) {
	var receipt broker.Receipt
	err := c.call(ctx, http.MethodPost, "/topics/"+url.PathEscape(topic)+"/messages", p, &receipt)
	return receipt, err
}

// Forward passes a message on, as broker.Forward does, through one node.
func (c *Client) Forward(ctx context.Context, topic string, m broker.Forwarded) error {
	err := broker.Forward(ctx, c.http, c.address(), topic, m)
	c.failed(err)
	return err
}

// Fetch reads up to max messages of a partition from offset. Those whose time
// to live has run out are left out, unless expired is true.
func (c *Client) Fetch(ctx context.Context, topic string, partition int, offset uint64, max int, expired bool) ([]broker.Message, error) {
	path := fmt.Sprintf("/topics/%s/partitions/%d?offset=%d&max=%d", url.PathEscape(topic), partition, offset, max)
	if expired {
		path += "&expired=include"
	}
	var messages []broker.Message
	err := c.call(ctx, http.MethodGet, path, nil, &messages)
	return messages, err
}

func groupPath(group, topic, op string) string {
	return "/groups/" + url.PathEscape(group) + "/topics/" + url.PathEscape(topic) + "/" + op
}

// Join makes member part of a group, or says it is still there, and returns
// what it should consume.
func (c *Client) Join(ctx context.Context, group, topic, member string) (broker.Assignment, error) {
	var assignment broker.Assignment
	err := c.call(ctx, http.MethodPost, groupPath(group, topic, "join"), map[string]string{"member": member}, &assignment)
	return assignment, err
}

// Leave takes member out of a group.
func (c *Client) Leave(ctx context.Context, group, topic, member string) error {
	return c.call(ctx, http.MethodPost, groupPath(group, topic, "leave"), map[string]string{"member": member}, nil)
}

// Offsets returns how far a group has got, by partition.
func (c *Client) Offsets(ctx context.Context, group, topic string) (map[int]uint64, error) {
	offsets := map[int]uint64{}
	err := c.call(ctx, http.MethodGet, groupPath(group, topic, "offsets"), nil, &offsets)
	return offsets, err
}

// Commit commits a transaction.
func (c *Client) Commit(ctx context.Context, t broker.Transaction) (broker.Committed, error) {
	var done broker.Committed
	err := c.call(ctx, http.MethodPost, "/transactions", t, &done)
	return done, err
}

// Sender sends messages one at a time, so that each is stored once however
// often it has to be tried. Its name must not be in use by anyone else, now or
// before: the broker refuses a number it has seen.
type Sender struct {
	client *Client
	name   string

	mu  sync.Mutex
	seq uint64
}

// Sender returns a sender of this name.
func (c *Client) Sender(name string) *Sender { return &Sender{client: c, name: name} }

// Send stores a message, trying until it is stored, refused, or ctx ends.
func (s *Sender) Send(ctx context.Context, topic string, p Publication) (broker.Receipt, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seq++
	p.Producer, p.Seq = s.name, s.seq
	var receipt broker.Receipt
	err := retry(ctx, func() (err error) {
		receipt, err = s.client.Produce(ctx, topic, p)
		return err
	})
	return receipt, err
}

// Purge removes the messages of a partition before an offset, or all of them if
// before is nil.
func (c *Client) Purge(ctx context.Context, topic string, partition int, before *uint64) (broker.Purged, error) {
	var purged broker.Purged
	path := fmt.Sprintf("/topics/%s/partitions/%d/messages", url.PathEscape(topic), partition)
	err := c.call(ctx, http.MethodDelete, path, map[string]*uint64{"before": before}, &purged)
	return purged, err
}
