package transform

import (
	"context"
	"fmt"
	"maps"

	"github.com/muratcanozdemir/data_structures/capstone/broker"
	"github.com/muratcanozdemir/data_structures/capstone/mq"
)

// ANCHOR: canonical

// Canonical is the one model of some data that applications which each have
// their own format share. An application is added by saying how its format is
// read into the model, and written from it. N applications then need 2N
// translations, not one for every pair.
type Canonical[T any] struct {
	model  mq.Mapper[T]
	format string
	from   map[string]func(broker.Message) (T, error)
	to     map[string]mq.Mapper[T]
}

// NewCanonical returns a model whose own messages are JSON marked with format.
func NewCanonical[T any](format string, key func(T) string) *Canonical[T] {
	return &Canonical[T]{model: mq.JSON(format, key), format: format,
		from: map[string]func(broker.Message) (T, error){}, to: map[string]mq.Mapper[T]{}}
}

// Add says that an application's messages are marked with format and mapped to
// the model by mapper. Add every application before making handlers.
func (c *Canonical[T]) Add(format string, mapper mq.Mapper[T]) {
	c.from[format] = mapper.Decode
	c.to[format] = mapper
}

// Normalize takes messages in any of the added formats, or in the model's own,
// and sends them to the topic to in the model's. The format header says which a
// message is in, so one without it is invalid.
func (c *Canonical[T]) Normalize(to string) mq.Handler {
	return func(_ context.Context, m broker.Message) (out []broker.Outgoing, err error) {
		defer func() { count("normalize", err) }()
		format := m.Headers[broker.FormatHeader]
		read := c.from[format]
		if format == c.format {
			read = c.model.Decode
		}
		if read == nil {
			return nil, fmt.Errorf("%w: no way to read %q", mq.ErrInvalid, format)
		}
		v, err := read(m)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", mq.ErrInvalid, err)
		}
		return written(to, c.model, m, v)
	}
}

// Deliver takes messages of the model and sends them to the topic to in the
// format of an application that was added.
func (c *Canonical[T]) Deliver(to, format string) (mq.Handler, error) {
	mapper := c.to[format]
	if mapper == nil {
		return nil, fmt.Errorf("transform: no way to write %q", format)
	}
	return func(_ context.Context, m broker.Message) (out []broker.Outgoing, err error) {
		defer func() { count("deliver", err) }()
		v, err := c.model.Decode(m)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", mq.ErrInvalid, err)
		}
		return written(to, mapper, m, v)
	}, nil
}

// ANCHOR_END: canonical

// written is v as mapper writes it, with the headers of the message it came
// from. The mapper's headers win.
func written[T any](to string, mapper mq.Mapper[T], from broker.Message, v T) ([]broker.Outgoing, error) {
	p, err := mapper.Encode(v)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", mq.ErrInvalid, err)
	}
	headers := maps.Clone(from.Headers)
	if headers == nil {
		headers = map[string]string{}
	}
	delete(headers, broker.FormatHeader)
	maps.Copy(headers, p.Headers)
	key := p.Key
	if key == "" {
		key = from.Key
	}
	return []broker.Outgoing{{Topic: to, Key: key, Value: p.Value, Headers: headers}}, nil
}
