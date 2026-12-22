package mq

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/broker"
	"github.com/muratcanozdemir/data_structures/capstone/group"
)

// start runs a broker of three nodes and returns a client of it.
func start(t *testing.T, topics map[string]int) *Client {
	t.Helper()
	config := broker.Config{Nodes: map[string]string{}, Topics: topics}
	listeners := map[string]net.Listener{}
	for i := 1; i <= 3; i++ {
		id := fmt.Sprintf("b%d", i)
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		listeners[id], config.Nodes[id] = l, l.Addr().String()
	}
	var addresses []string
	for id, l := range listeners {
		s, err := broker.Open(id, t.TempDir(), config, broker.Options{Raft: group.Options{Tick: 20 * time.Millisecond}})
		if err != nil {
			t.Fatal(err)
		}
		server := &http.Server{Handler: s.Handler()}
		go server.Serve(l)
		t.Cleanup(func() { server.Close(); s.Close() })
		addresses = append(addresses, config.Nodes[id])
	}
	c, err := New(addresses, Options{})
	if err != nil {
		t.Fatal(err)
	}
	// Wait for every group to have a leader.
	ctx := timeout(t)
	for topic, partitions := range topics {
		for p := range partitions {
			if err := retry(ctx, func() error { _, err := c.Fetch(ctx, topic, p, 0, 1, false); return err }); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := retry(ctx, func() error { _, err := c.Offsets(ctx, "none", "none"); return err }); err != nil {
		t.Fatal(err)
	}
	return c
}

func timeout(t *testing.T) context.Context {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	t.Cleanup(cancel)
	return ctx
}

// read returns everything in a topic.
func read(t *testing.T, c *Client, topic string, partitions int) (out []broker.Message) {
	t.Helper()
	ctx := timeout(t)
	for p := range partitions {
		if err := retry(ctx, func() error {
			some, err := c.Fetch(ctx, topic, p, 0, 500, false)
			if err == nil {
				out = append(out, some...)
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	return out
}

// until polls until done reports true.
func until(t *testing.T, done func() bool, consumers []*Consumer, handle Handler) {
	t.Helper()
	ctx := timeout(t)
	for !done() {
		for _, c := range consumers {
			c.Poll(ctx, handle)
		}
		if ctx.Err() != nil {
			t.Fatal("never done")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

type order struct {
	Customer string
	Items    int
}

type bill struct{ Cents int }

var (
	orders = JSON("order/1", func(o order) string { return o.Customer })
	bills  = JSON[bill]("bill/1", nil)
)

func price(_ context.Context, o order) (bill, error) {
	if o.Items < 0 {
		return bill{}, fmt.Errorf("%w: %d items", ErrInvalid, o.Items)
	}
	return bill{o.Items * 250}, nil
}

func TestGatewayAsksAServiceThroughTheBroker(t *testing.T) {
	c := start(t, map[string]int{"orders": 2, "answers": 2, "dead": 1})
	service, err := c.Consumer(ConsumerConfig{Group: "pricing", Topic: "orders", Member: "one", DeadLetter: "dead"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(timeout(t))
	var running sync.WaitGroup
	running.Add(1)
	go func() {
		defer running.Done()
		service.Run(ctx, Activate(orders, bills, price))
	}()
	defer running.Wait()
	defer stop()

	gateway := NewGateway(c, "orders", orders, bills, "answers", 2)
	for items := 1; items <= 3; items++ {
		got, err := gateway.Ask(ctx, order{"ann", items})
		if err != nil || got.Cents != items*250 {
			t.Fatal(got, err)
		}
	}
	if _, err := gateway.Ask(ctx, order{"ann", -1}); !errors.Is(err, ErrFailed) || !strings.Contains(err.Error(), "-1 items") {
		t.Fatal(err)
	}
	// Sent without waiting: nothing is answered, and what cannot be done is
	// set aside.
	if err := gateway.Send(ctx, order{"bob", 1}); err != nil {
		t.Fatal(err)
	}
	if err := gateway.Send(ctx, order{"bob", -2}); err != nil {
		t.Fatal(err)
	}
	for len(read(t, c, "dead", 1)) == 0 && ctx.Err() == nil {
		time.Sleep(10 * time.Millisecond)
	}
	if dead := read(t, c, "dead", 1); len(dead) != 1 || !strings.Contains(dead[0].Headers[broker.ReasonHeader], "-2 items") {
		t.Fatal(dead)
	}
	if answers := read(t, c, "answers", 2); len(answers) != 4 {
		t.Fatal(answers)
	}
	short, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	quiet := NewGateway(c, "dead", orders, bills, "answers", 2)
	if _, err := quiet.Ask(short, order{"cy", 1}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("answered by nobody:", err)
	}
	if _, err := NewGateway(c, "orders", orders, bills, "", 0).Ask(ctx, order{}); err == nil {
		t.Fatal("asked with nowhere to be answered")
	}
}

// Workers share the messages, those of one key stay in order, those not wanted
// are passed over, and each message leads to one output though the members of
// the group change.
func TestConsumersDispatchSelectAndCommitTogether(t *testing.T) {
	c := start(t, map[string]int{"in": 3, "out": 1, "dead": 1, "invalid": 1})
	ctx := timeout(t)
	sender := c.Sender("test")
	const total = 60
	for i := range total {
		kind := []string{"wanted", "unwanted"}[i%2]
		if _, err := sender.Send(ctx, "in", Publication{Key: fmt.Sprint(i % 5), Value: fmt.Sprint(i),
			Headers: map[string]string{"kind": kind}}); err != nil {
			t.Fatal(err)
		}
	}
	var mu sync.Mutex
	seen := map[string][]int{}
	var flaky int
	handle := func(_ context.Context, m broker.Message) ([]broker.Outgoing, error) {
		mu.Lock()
		defer mu.Unlock()
		var n int
		fmt.Sscan(m.Value, &n)
		switch n {
		case 10: // fails once
			if flaky++; flaky == 1 {
				return nil, errors.New("try again")
			}
		case 20:
			return nil, errors.New("always")
		case 30:
			return nil, fmt.Errorf("%w: thirty", ErrInvalid)
		}
		seen[m.Key] = append(seen[m.Key], n)
		return []broker.Outgoing{{Topic: "out", Key: m.Key, Value: m.Value}}, nil
	}
	var consumers []*Consumer
	for _, member := range []string{"a", "b"} {
		consumer, err := c.Consumer(ConsumerConfig{Group: "g", Topic: "in", Member: member, Workers: 4, Max: 7,
			Select:     func(m broker.Message) bool { return m.Headers["kind"] == "wanted" },
			DeadLetter: "dead", Invalid: "invalid"})
		if err != nil {
			t.Fatal(err)
		}
		consumers = append(consumers, consumer)
	}
	const answered = total/2 - 2
	until(t, func() bool { return len(read(t, c, "out", 1)) >= answered }, consumers, handle)
	if err := consumers[1].Close(ctx); err != nil {
		t.Fatal(err)
	}
	until(t, func() bool {
		offsets, err := c.Offsets(ctx, "g", "in")
		sum := uint64(0)
		for _, at := range offsets {
			sum += at
		}
		// The last message of a partition may be one that is passed over, and
		// with nothing selected after it the place still moves.
		return err == nil && sum == total
	}, consumers[:1], handle)

	out := read(t, c, "out", 1)
	values := map[string]int{}
	for _, m := range out {
		values[m.Value]++
	}
	if len(out) != answered || len(values) != answered {
		t.Fatalf("%d outputs, %d different, want %d", len(out), len(values), answered)
	}
	for key, numbers := range seen {
		if !slices.IsSorted(slices.Compact(numbers)) {
			t.Error("key", key, "out of order:", numbers)
		}
	}
	dead, invalid := read(t, c, "dead", 1), read(t, c, "invalid", 1)
	if len(dead) != 1 || dead[0].Value != "20" || len(invalid) != 1 || invalid[0].Value != "30" ||
		!strings.HasPrefix(dead[0].Headers[broker.OriginHeader], "in/") {
		t.Fatal(dead, invalid)
	}
}

func TestAConsumerWithNowhereToPutAFailureStopsThere(t *testing.T) {
	c := start(t, map[string]int{"in": 1})
	ctx := timeout(t)
	sender := c.Sender("test")
	for _, value := range []string{"good", "bad", "after"} {
		if _, err := sender.Send(ctx, "in", Publication{Value: value}); err != nil {
			t.Fatal(err)
		}
	}
	consumer, err := c.Consumer(ConsumerConfig{Group: "g", Topic: "in", Member: "a", Attempts: 2})
	if err != nil {
		t.Fatal(err)
	}
	tries := 0
	handle := func(_ context.Context, m broker.Message) ([]broker.Outgoing, error) {
		if m.Value == "bad" {
			tries++
			return nil, errors.New("no")
		}
		return nil, nil
	}
	n, err := consumer.Poll(ctx, handle)
	if n != 1 || err == nil || tries != 2 {
		t.Fatal(n, err, tries)
	}
	offsets, err := c.Offsets(ctx, "g", "in")
	if err != nil || offsets[0] != 1 {
		t.Fatal(offsets, err)
	}
	// More outputs than a transaction holds cannot be committed.
	many := func(context.Context, broker.Message) ([]broker.Outgoing, error) {
		return make([]broker.Outgoing, maxSent+1), nil
	}
	if n, err := consumer.Poll(ctx, many); n != 0 || err == nil {
		t.Fatal(n, err)
	}
}

func TestRefusals(t *testing.T) {
	if _, err := New(nil, Options{}); err == nil {
		t.Error("a client of no broker")
	}
	c := start(t, map[string]int{"in": 1})
	if _, err := c.Consumer(ConsumerConfig{}); err == nil {
		t.Error("a consumer of nothing")
	}
	ctx := timeout(t)
	if _, err := c.Sender("s").Send(ctx, "nowhere", Publication{}); !Refused(err) || Conflict(err) {
		t.Error(err)
	}
	if _, err := c.Commit(ctx, broker.Transaction{}); !Refused(err) {
		t.Error(err)
	}
	done, err := c.Commit(ctx, broker.Transaction{Producer: "p", Seq: 1, Messages: []broker.Outgoing{{Topic: "in", Value: "v"}}})
	if err != nil || done.Duplicate {
		t.Fatal(done, err)
	}
	if done, err = c.Commit(ctx, broker.Transaction{Producer: "p", Seq: 1}); err != nil || !done.Duplicate {
		t.Fatal(done, err)
	}
	for len(read(t, c, "in", 1)) == 0 {
		time.Sleep(10 * time.Millisecond)
	}
	if _, err := orders.Decode(broker.Message{Headers: map[string]string{broker.FormatHeader: "order/2"}}); !errors.Is(err, ErrFormat) {
		t.Error(err)
	}
	if _, err := orders.Decode(broker.Message{Value: "{"}); !errors.Is(err, ErrFormat) {
		t.Error(err)
	}
}
