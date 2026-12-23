package transform

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"

	"github.com/muratcanozdemir/data_structures/capstone/broker"
	"github.com/muratcanozdemir/data_structures/capstone/mq"
)

// object reads a message's value as a JSON object, keeping its numbers as they
// are written.
func object(m broker.Message) (map[string]any, error) {
	decoder := json.NewDecoder(bytes.NewReader([]byte(m.Value)))
	decoder.UseNumber()
	var fields map[string]any
	if err := decoder.Decode(&fields); err != nil || fields == nil {
		return nil, fmt.Errorf("%w: not a JSON object", mq.ErrInvalid)
	}
	if _, err := decoder.Token(); err != io.EOF {
		return nil, fmt.Errorf("%w: more than one JSON object", mq.ErrInvalid)
	}
	return fields, nil
}

// changed is the message with new fields, marked with format if that is given.
func changed(to, format string, m broker.Message, fields map[string]any) ([]broker.Outgoing, error) {
	value, err := json.Marshal(fields)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", mq.ErrInvalid, err)
	}
	headers := maps.Clone(m.Headers)
	if format != "" {
		if headers == nil {
			headers = map[string]string{}
		}
		headers[broker.FormatHeader] = format
	}
	return []broker.Outgoing{{Topic: to, Key: m.Key, Value: string(value), Headers: headers}}, nil
}

// ErrUnknown is what a Lookup returns when it has nothing for a key.
var ErrUnknown = errors.New("transform: nothing is known of this")

// Lookup finds what is known about a key.
type Lookup func(ctx context.Context, key string) (map[string]any, error)

// ANCHOR: enrich

// Enrich adds what lookup knows about the field named by to each message, and
// sends the result to the topic to, marked with format if that is not empty. A
// field the message has already is left as it is. A message without the field,
// or about something unknown, is invalid; any other failure of the lookup is
// tried again by the consumer.
func Enrich(to, format, field string, lookup Lookup) mq.Handler {
	return func(ctx context.Context, m broker.Message) (out []broker.Outgoing, err error) {
		defer func() { count("enrich", err) }()
		fields, err := object(m)
		if err != nil {
			return nil, err
		}
		key, ok := fields[field]
		if !ok {
			return nil, fmt.Errorf("%w: no field %q", mq.ErrInvalid, field)
		}
		known, err := lookup(ctx, fmt.Sprint(key))
		if errors.Is(err, ErrUnknown) {
			return nil, fmt.Errorf("%w: %w", mq.ErrInvalid, err)
		} else if err != nil {
			return nil, err
		}
		all := maps.Clone(known)
		if all == nil {
			all = map[string]any{}
		}
		maps.Copy(all, fields)
		return changed(to, format, m, all)
	}
}

// ANCHOR_END: enrich

// ANCHOR: filter

// Keep sends on each message with only the fields named, so that its readers
// get, and depend on, no more than they need. Fields it lacks stay absent.
func Keep(to, format string, fields ...string) mq.Handler {
	return func(_ context.Context, m broker.Message) (out []broker.Outgoing, err error) {
		defer func() { count("keep", err) }()
		all, err := object(m)
		if err != nil {
			return nil, err
		}
		kept := map[string]any{}
		for _, field := range fields {
			if v, ok := all[field]; ok {
				kept[field] = v
			}
		}
		return changed(to, format, m, kept)
	}
}

// ANCHOR_END: filter
