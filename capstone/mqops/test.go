package mqops

import (
	"context"
	"fmt"
	"maps"

	"github.com/muratcanozdemir/data_structures/capstone/broker"
	"github.com/muratcanozdemir/data_structures/capstone/mq"
)

// TestHeader marks a message as made up, to see that the system works.
const TestHeader = "test"

// IsTest reports whether a message is a test.
func IsTest(m broker.Message) bool { return m.Headers[TestHeader] != "" }

type marked[T any] struct{ mq.Mapper[T] }

func (m marked[T]) Encode(v T) (mq.Publication, error) {
	p, err := m.Mapper.Encode(v)
	p.Headers = maps.Clone(p.Headers)
	if p.Headers == nil {
		p.Headers = map[string]string{}
	}
	p.Headers[TestHeader] = "true"
	return p, err
}

// Marked is a mapper whose messages are marked as tests, for the gateway of a
// Prober.
func Marked[T any](m mq.Mapper[T]) mq.Mapper[T] { return marked[T]{m} }

// ANCHOR: separate

// SeparateTests keeps tests out of real output: what a handler would send to
// real in answer to a test goes to tests instead, still marked. Answers to
// whoever asked go where they were asked for.
func SeparateTests(handle mq.Handler, real, tests string) mq.Handler {
	return func(ctx context.Context, m broker.Message) ([]broker.Outgoing, error) {
		out, err := handle(ctx, m)
		if !IsTest(m) {
			return out, err
		}
		for i := range out {
			if out[i].Topic == real {
				out[i].Topic = tests
			}
			headers := maps.Clone(out[i].Headers)
			if headers == nil {
				headers = map[string]string{}
			}
			headers[TestHeader] = m.Headers[TestHeader]
			out[i].Headers = headers
		}
		return out, err
	}
}

// ANCHOR_END: separate

// Prober asks a running system a question whose answer is known.
type Prober[Request, Response any] struct {
	// Gateway should be made with a Marked request mapper.
	Gateway *mq.Gateway[Request, Response]
	Request Request
	// Check says what is wrong with an answer, or nil.
	Check func(Response) error
}

// Probe sends one test message and checks the answer. A system that does not
// answer before ctx ends is failing too.
func (p Prober[Request, Response]) Probe(ctx context.Context) (err error) {
	defer probes.Time()(&err)
	response, err := p.Gateway.Ask(ctx, p.Request)
	if err != nil {
		return fmt.Errorf("mqops: the test message: %w", err)
	}
	if err := p.Check(response); err != nil {
		return fmt.Errorf("mqops: the test message was answered wrongly: %w", err)
	}
	return nil
}
