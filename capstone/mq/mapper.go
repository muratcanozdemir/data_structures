package mq

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/muratcanozdemir/data_structures/capstone/broker"
)

// ErrFormat means that a message is not one a mapper can read.
var ErrFormat = errors.New("mq: the message is in another format")

// Mapper turns values of one type into messages and back, so that the types a
// program works with know nothing of the broker.
type Mapper[T any] interface {
	Encode(T) (Publication, error)
	Decode(broker.Message) (T, error)
}

type jsonMapper[T any] struct {
	format string
	key    func(T) string
}

// JSON maps values to JSON messages marked with format, such as "order/1". A
// message marked with another is refused with ErrFormat; an unmarked one is
// read. key, if not nil, gives each message its key, and with that its place in
// the order of its partition.
func JSON[T any](format string, key func(T) string) Mapper[T] {
	return jsonMapper[T]{format, key}
}

func (m jsonMapper[T]) Encode(v T) (Publication, error) {
	data, err := json.Marshal(v)
	if err != nil {
		return Publication{}, err
	}
	p := Publication{Value: string(data), Headers: map[string]string{broker.FormatHeader: m.format}}
	if m.key != nil {
		p.Key = m.key(v)
	}
	return p, nil
}

func (m jsonMapper[T]) Decode(message broker.Message) (v T, err error) {
	if f := message.Headers[broker.FormatHeader]; f != "" && f != m.format {
		return v, fmt.Errorf("%w: %q, not %q", ErrFormat, f, m.format)
	}
	if err := json.Unmarshal([]byte(message.Value), &v); err != nil {
		return v, fmt.Errorf("%w: %w", ErrFormat, err)
	}
	return v, nil
}
