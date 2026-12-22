package transform

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"strings"

	"github.com/muratcanozdemir/data_structures/capstone/broker"
	"github.com/muratcanozdemir/data_structures/capstone/mq"
)

// SlipHeader lists the topics a message has still to go to, after the one it is
// on, separated by commas.
const SlipHeader = "routing-slip"

// Slipped returns a message addressed to the first of the steps, with the rest
// on its routing slip. Each step is a topic, and the last is where the message
// ends up.
func Slipped(m broker.Outgoing, steps ...string) (broker.Outgoing, error) {
	if len(steps) == 0 {
		return m, errors.New("transform: a routing slip needs a step")
	}
	for _, step := range steps {
		if step == "" || strings.Contains(step, ",") {
			return m, fmt.Errorf("transform: %q cannot be on a routing slip", step)
		}
	}
	m.Topic = steps[0]
	m.Headers = maps.Clone(m.Headers)
	if m.Headers == nil {
		m.Headers = map[string]string{}
	}
	delete(m.Headers, SlipHeader)
	if len(steps) > 1 {
		m.Headers[SlipHeader] = strings.Join(steps[1:], ",")
	}
	return m, nil
}

// ANCHOR: slip

// Step is one stop on a routing slip. It does its work on the message and
// passes the result to the next stop, whatever that is: the step knows nothing
// of the route. A message with nothing left on its slip has arrived, and is
// invalid here.
func Step(work func(context.Context, broker.Message) (broker.Message, error)) mq.Handler {
	return func(ctx context.Context, m broker.Message) (out []broker.Outgoing, err error) {
		defer func() { count("step", err) }()
		slip := m.Headers[SlipHeader]
		if slip == "" {
			return nil, fmt.Errorf("%w: no stop left on its routing slip", mq.ErrInvalid)
		}
		done, err := work(ctx, m)
		if err != nil {
			return nil, err
		}
		// The slip is the one the message came with: a step cannot change it.
		headers := maps.Clone(done.Headers)
		if headers == nil {
			headers = map[string]string{}
		}
		next, err := Slipped(broker.Outgoing{Key: done.Key, Value: done.Value, Headers: headers},
			strings.Split(slip, ",")...)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", mq.ErrInvalid, err)
		}
		return []broker.Outgoing{next}, nil
	}
}

// ANCHOR_END: slip
