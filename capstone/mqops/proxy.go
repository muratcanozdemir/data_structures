package mqops

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"maps"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/broker"
	"github.com/muratcanozdemir/data_structures/capstone/mq"
)

// Proxy stands between those who ask and a service. A request passes through it
// with the answer directed back to the proxy, which notes how long the service
// took and passes the answer on to where it was wanted. What it needs for that
// travels in the correlation identifier, which the service returns as it got it,
// so the proxy holds no state that a restart would lose.
type Proxy struct {
	service, replies string // topics: where requests go, and answers come back
	now              func() time.Time

	mu    sync.Mutex
	stats Stats
}

// Stats are what a proxy has seen.
type Stats struct {
	Requests, Answers, Failures int
	// Total and Slowest are the times between a request passing and its answer.
	Total, Slowest time.Duration
}

// NewProxy returns a proxy for the service that reads the topic service, which
// answers to the topic replies.
func NewProxy(service, replies string) *Proxy {
	return &Proxy{service: service, replies: replies, now: time.Now}
}

// Stats returns what the proxy has seen so far.
func (p *Proxy) Stats() Stats {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.stats
}

var encoding = base64.RawURLEncoding

// ANCHOR: proxy

// Requests is the handler for the topic callers send to.
func (p *Proxy) Requests(_ context.Context, m broker.Message) ([]broker.Outgoing, error) {
	out := onward(p.service, m)
	out.Headers = maps.Clone(m.Headers)
	if wanted := m.Headers[mq.ReplyToHeader]; wanted != "" {
		out.Headers[mq.ReplyToHeader] = p.replies
		out.Headers[mq.CorrelationHeader] = fmt.Sprintf("%d.%s.%s", p.now().UnixMicro(),
			encoding.EncodeToString([]byte(wanted)), m.Headers[mq.CorrelationHeader])
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.stats.Requests++
	return []broker.Outgoing{out}, nil
}

// Replies is the handler for the topic the service answers to.
func (p *Proxy) Replies(_ context.Context, m broker.Message) (_ []broker.Outgoing, err error) {
	sent, wanted, correlation, err := unwrap(m.Headers[mq.CorrelationHeader])
	if err != nil {
		return nil, fmt.Errorf("%w: %w", mq.ErrInvalid, err)
	}
	took := p.now().Sub(sent)
	answers.Inc()
	out := onward(wanted, m)
	out.Key = correlation
	out.Headers = maps.Clone(m.Headers)
	out.Headers[mq.CorrelationHeader] = correlation
	p.mu.Lock()
	defer p.mu.Unlock()
	p.stats.Answers++
	if m.Headers[mq.FailedHeader] != "" {
		p.stats.Failures++
	}
	p.stats.Total += took
	p.stats.Slowest = max(p.stats.Slowest, took)
	return []broker.Outgoing{out}, nil
}

// ANCHOR_END: proxy

func unwrap(correlation string) (sent time.Time, replyTo, original string, err error) {
	parts := strings.SplitN(correlation, ".", 3)
	if len(parts) != 3 {
		return sent, "", "", errors.New("mqops: an answer the proxy did not ask for")
	}
	micros, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil {
		return sent, "", "", err
	}
	topic, err := encoding.DecodeString(parts[1])
	if err != nil || len(topic) == 0 {
		return sent, "", "", errors.New("mqops: no topic to answer to")
	}
	return time.UnixMicro(micros), string(topic), parts[2], nil
}
