package connect

import (
	"context"
	"errors"
	"maps"
	"sync"

	"github.com/muratcanozdemir/data_structures/capstone/broker"
	"github.com/muratcanozdemir/data_structures/capstone/mq"
	"github.com/muratcanozdemir/data_structures/capstone/transform"
)

// SenderHeader names the application that put a message on the bus.
const SenderHeader = "bus-from"

// Application is one that is attached to a bus. It writes what it has to say to
// its Out topic and reads what others said from its In topic, in its own format
// both ways, and knows nothing of who they are.
type Application[T any] struct {
	Name   string
	Format string
	Mapper mq.Mapper[T]
	Out    string // the application sends here
	In     string // and receives here
}

// Bus is a topic in a canonical model, with adapters that take each
// application's messages on to it and off it. Adding an application changes
// none of the others.
type Bus[T any] struct {
	client *mq.Client
	topic  string
	model  *transform.Canonical[T]
}

// NewBus returns a bus on a topic, carrying messages of the model marked format.
func NewBus[T any](client *mq.Client, topic, format string, key func(T) string) *Bus[T] {
	return &Bus[T]{client: client, topic: topic, model: transform.NewCanonical(format, key)}
}

// ANCHOR: bus

// Attach returns the two consumers that connect an application: one puts what
// it sends on the bus, in the model, and one brings it what the others sent, in
// its format. dead is the topic for messages that cannot be carried. Attach
// every application before running any.
func (b *Bus[T]) Attach(app Application[T], dead string) (*Adapter, error) {
	if app.Name == "" || app.Format == "" || app.Mapper == nil || app.Out == "" || app.In == "" {
		return nil, errors.New("connect: an application needs a name, a format, a mapper and two topics")
	}
	b.model.Add(app.Format, app.Mapper)
	out, err := b.client.Consumer(mq.ConsumerConfig{Group: "bus-" + app.Name, Topic: app.Out, Member: "adapter", DeadLetter: dead})
	if err != nil {
		return nil, err
	}
	in, err := b.client.Consumer(mq.ConsumerConfig{Group: "bus-" + app.Name, Topic: b.topic, Member: "adapter", DeadLetter: dead,
		// Nobody is told what they said themselves.
		Select: func(m broker.Message) bool { return m.Headers[SenderHeader] != app.Name }})
	if err != nil {
		return nil, err
	}
	normalize := b.model.Normalize(b.topic)
	deliver, err := b.model.Deliver(app.In, app.Format)
	if err != nil {
		return nil, err
	}
	send := func(ctx context.Context, m broker.Message) ([]broker.Outgoing, error) {
		// The application writes its own format, marked or not.
		m.Headers = maps.Clone(m.Headers)
		if m.Headers == nil {
			m.Headers = map[string]string{}
		}
		m.Headers[broker.FormatHeader] = app.Format
		sent, err := normalize(ctx, m)
		for i := range sent {
			sent[i].Headers[SenderHeader] = app.Name
		}
		return sent, err
	}
	return &Adapter{out: out, in: in, send: send, deliver: deliver}, nil
}

// ANCHOR_END: bus

// Adapter connects one application to a bus.
type Adapter struct {
	out, in       *mq.Consumer
	send, deliver mq.Handler
}

// Step carries what is waiting, both ways, and returns how many messages.
func (a *Adapter) Step(ctx context.Context) (int, error) {
	sent, err := a.out.Poll(ctx, a.send)
	delivered, failure := a.in.Poll(ctx, a.deliver)
	moved.Add(float64(sent+delivered), "bus")
	return sent + delivered, errors.Join(err, failure)
}

// Run carries messages until the context ends.
func (a *Adapter) Run(ctx context.Context) {
	var both sync.WaitGroup
	both.Add(2)
	go func() { defer both.Done(); a.out.Run(ctx, a.send) }()
	go func() { defer both.Done(); a.in.Run(ctx, a.deliver) }()
	both.Wait()
}
