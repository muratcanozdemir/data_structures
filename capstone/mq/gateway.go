package mq

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"maps"
	"sync"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/backoff"
	"github.com/muratcanozdemir/data_structures/capstone/broker"
)

// The headers of a question and its answer: ReplyTo names the topic the answer
// is to go to, and Correlation says which question it answers.
const (
	ReplyToHeader     = "reply-to"
	CorrelationHeader = "correlation-id"
	// FailedHeader, on an answer, gives why there is none.
	FailedHeader = "failed"
)

// ErrFailed means that the service answered that it could not do as asked.
var ErrFailed = errors.New("mq: the service failed")

// Gateway offers a program two methods in its own types, and keeps the
// messaging behind them.
type Gateway[Request, Response any] struct {
	client   *Client
	sender   *Sender
	topic    string
	requests Mapper[Request]
	replies  Mapper[Response]
	// The topic answers come back to, and its partitions.
	replyTo    string
	partitions int

	mu   sync.Mutex
	next []uint64 // by partition of the reply topic: the first not yet looked at
}

// NewGateway returns a gateway that sends to topic. For Ask, replyTo is a topic
// of so many partitions that answers come back to; without it, only Send can be
// used.
func NewGateway[Request, Response any](client *Client, topic string, requests Mapper[Request], replies Mapper[Response], replyTo string, partitions int) *Gateway[Request, Response] {
	return &Gateway[Request, Response]{client: client, sender: client.Sender("gateway/" + rand.Text()), topic: topic,
		requests: requests, replies: replies, replyTo: replyTo, partitions: partitions, next: make([]uint64, partitions)}
}

// Send sends a request and does not wait for anything.
func (g *Gateway[Request, Response]) Send(ctx context.Context, request Request) error {
	p, err := g.requests.Encode(request)
	if err != nil {
		return err
	}
	_, err = g.sender.Send(ctx, g.topic, p)
	return err
}

// ANCHOR: ask

// Ask sends a request and waits for its answer, until ctx ends. Calls wait in
// turn: each looks through the reply topic for its own.
func (g *Gateway[Request, Response]) Ask(ctx context.Context, request Request) (response Response, err error) {
	if g.replyTo == "" || g.partitions < 1 {
		return response, errors.New("mq: this gateway has nowhere to be answered")
	}
	p, err := g.requests.Encode(request)
	if err != nil {
		return response, err
	}
	id := rand.Text()
	p.Headers = maps.Clone(p.Headers)
	if p.Headers == nil {
		p.Headers = map[string]string{}
	}
	p.Headers[ReplyToHeader], p.Headers[CorrelationHeader] = g.replyTo, id

	g.mu.Lock()
	defer g.mu.Unlock()
	if _, err := g.sender.Send(ctx, g.topic, p); err != nil {
		return response, err
	}
	for wait := time.Millisecond; ; wait = min(2*wait, 50*time.Millisecond) {
		answer, found, err := g.look(ctx, id)
		switch {
		case err != nil && Refused(err):
			return response, err
		case found && answer.Headers[FailedHeader] != "":
			return response, fmt.Errorf("%w: %s", ErrFailed, answer.Headers[FailedHeader])
		case found:
			return g.replies.Decode(answer)
		}
		if err := backoff.Sleep(ctx, wait); err != nil {
			return response, fmt.Errorf("mq: no answer: %w", err)
		}
	}
}

// ANCHOR_END: ask

// look reads what is new in the reply topic for the answer to id. Answers to
// others that it passes are to questions no longer waited for.
func (g *Gateway[Request, Response]) look(ctx context.Context, id string) (answer broker.Message, found bool, err error) {
	for partition := range g.partitions {
		for {
			messages, err := g.client.Fetch(ctx, g.replyTo, partition, g.next[partition], 100, false)
			if err != nil {
				return answer, false, err
			}
			for _, m := range messages {
				g.next[partition] = m.Offset + 1
				if m.Headers[CorrelationHeader] == id {
					return m, true, nil
				}
			}
			if len(messages) == 0 {
				break
			}
		}
	}
	return answer, false, nil
}

// ANCHOR: activate

// Activate makes a handler that calls a service which knows nothing of
// messaging. If the request names a topic to answer to, the answer goes there
// with the request's correlation identifier. A service's error is answered if
// it wraps ErrInvalid; any other is tried again by the consumer.
func Activate[Request, Response any](requests Mapper[Request], replies Mapper[Response], service func(context.Context, Request) (Response, error)) Handler {
	return func(ctx context.Context, m broker.Message) ([]broker.Outgoing, error) {
		request, err := requests.Decode(m)
		if err != nil {
			return nil, err
		}
		response, err := service(ctx, request)
		replyTo := m.Headers[ReplyToHeader]
		var p Publication
		switch {
		case err != nil && errors.Is(err, ErrInvalid) && replyTo != "":
			reason := err.Error()
			p.Headers = map[string]string{FailedHeader: reason[:min(len(reason), 200)]}
		case err != nil:
			return nil, err
		case replyTo == "":
			return nil, nil
		default:
			if p, err = replies.Encode(response); err != nil {
				return nil, fmt.Errorf("%w: %w", ErrInvalid, err)
			}
		}
		headers := maps.Clone(p.Headers)
		if headers == nil {
			headers = map[string]string{}
		}
		headers[CorrelationHeader] = m.Headers[CorrelationHeader]
		return []broker.Outgoing{{Topic: replyTo, Key: m.Headers[CorrelationHeader], Value: p.Value, Headers: headers}}, nil
	}
}

// ANCHOR_END: activate
