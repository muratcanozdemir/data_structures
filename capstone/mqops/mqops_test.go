package mqops

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/broker"
	"github.com/muratcanozdemir/data_structures/capstone/group"
	"github.com/muratcanozdemir/data_structures/capstone/mq"
)

var topics = map[string]int{"in": 1, "out": 1, "copies": 1, "checks": 1, "control": 1,
	"ask": 1, "service": 1, "replies": 1, "answers": 1, "real": 1, "tests": 1}

// start runs a broker of one node and returns a client of it.
func start(t *testing.T) (*mq.Client, context.Context) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	config := broker.Config{Nodes: map[string]string{"b1": l.Addr().String()}, Topics: topics}
	s, err := broker.Open("b1", t.TempDir(), config, broker.Options{Raft: group.Options{Tick: 20 * time.Millisecond}})
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: s.Handler()}
	go server.Serve(l)
	t.Cleanup(func() { server.Close(); s.Close() })
	client, err := mq.New([]string{config.Nodes["b1"]}, mq.Options{})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	t.Cleanup(cancel)
	// Wait for every group to have a leader.
	for topic := range topics {
		for _, err := client.Fetch(ctx, topic, 0, 0, 1, false); err != nil; _, err = client.Fetch(ctx, topic, 0, 0, 1, false) {
			wait(t, ctx)
		}
	}
	for _, err := client.Offsets(ctx, "none", "none"); err != nil; _, err = client.Offsets(ctx, "none", "none") {
		wait(t, ctx)
	}
	return client, ctx
}

func wait(t *testing.T, ctx context.Context) {
	t.Helper()
	select {
	case <-ctx.Done():
		t.Fatal("timed out")
	case <-time.After(10 * time.Millisecond):
	}
}

func send(t *testing.T, ctx context.Context, c *mq.Client, topic, value string) {
	t.Helper()
	if _, err := c.Produce(ctx, topic, mq.Publication{Key: "k", Value: value}); err != nil {
		t.Fatal(err)
	}
}

// values returns what is in a topic, once there are at least n messages.
func values(t *testing.T, ctx context.Context, c *mq.Client, topic string, n int) (out []string) {
	t.Helper()
	for {
		messages, err := c.Fetch(ctx, topic, 0, 0, 500, false)
		if err == nil && len(messages) >= n {
			for _, m := range messages {
				out = append(out, m.Value)
			}
			return out
		}
		wait(t, ctx)
	}
}

// run keeps a consumer of topic going for the rest of the test.
func run(t *testing.T, ctx context.Context, c *mq.Client, topic string, handle mq.Handler) {
	t.Helper()
	consumer, err := c.Consumer(mq.ConsumerConfig{Group: "g-" + topic, Topic: topic, Member: "m", Poll: 5 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		consumer.Run(ctx, handle)
	}()
	t.Cleanup(func() { stop(); <-done })
}

func TestTapAndDetourSteerALiveTopic(t *testing.T) {
	c, ctx := start(t)
	var s Switch
	detour := Detour(&s, "out", "checks")
	consumer, err := c.Consumer(mq.ConsumerConfig{Group: "g", Topic: "in", Member: "m"})
	if err != nil {
		t.Fatal(err)
	}
	move := func(value string, handle mq.Handler) {
		t.Helper()
		send(t, ctx, c, "in", value)
		for n := 0; n == 0; {
			if err := s.Read(ctx, c, "control"); err != nil {
				t.Fatal(err)
			}
			n, _ = consumer.Poll(ctx, handle)
			if n == 0 {
				wait(t, ctx)
			}
		}
	}
	move("one", detour)
	send(t, ctx, c, "control", On)
	move("two", detour)
	send(t, ctx, c, "control", "nonsense")
	move("three", detour)
	send(t, ctx, c, "control", Off)
	move("four", detour)
	move("five", Tap("out", "copies"))
	if got := values(t, ctx, c, "out", 3); fmt.Sprint(got) != "[one four five]" {
		t.Fatal(got)
	}
	if got := values(t, ctx, c, "checks", 2); fmt.Sprint(got) != "[two three]" {
		t.Fatal(got)
	}
	if got := values(t, ctx, c, "copies", 1); fmt.Sprint(got) != "[five]" {
		t.Fatal(got)
	}

	// A switch that follows its topic turns when a message says so.
	followed, stop := context.WithCancel(ctx)
	var f Switch
	done := make(chan struct{})
	go func() { defer close(done); f.Follow(followed, c, "control", time.Millisecond) }()
	send(t, ctx, c, "control", On)
	for !f.On() {
		wait(t, ctx)
	}
	stop()
	<-done

	removed, err := Purge(ctx, c, "out", 1)
	if err != nil || removed != 3 {
		t.Fatal(removed, err)
	}
	send(t, ctx, c, "out", "after")
	if got := values(t, ctx, c, "out", 1); fmt.Sprint(got) != "[after]" {
		t.Fatal(got)
	}
	if _, err := Purge(ctx, c, "nowhere", 1); err == nil {
		t.Fatal("purged a topic that is not there")
	}
}

func TestStoreKeepsWhatTheBrokerNoLongerHas(t *testing.T) {
	c, ctx := start(t)
	path := filepath.Join(t.TempDir(), "store")
	send(t, ctx, c, "in", "a")
	send(t, ctx, c, "in", "b")
	values(t, ctx, c, "in", 2)
	store, err := OpenStore(c, path, map[string]int{"in": 1})
	if err != nil {
		t.Fatal(err)
	}
	if n, err := store.Collect(ctx); n != 2 || err != nil {
		t.Fatal(n, err)
	}
	if _, err := Purge(ctx, c, "in", 1); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = OpenStore(c, path, map[string]int{"in": 1})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	send(t, ctx, c, "in", "c")
	values(t, ctx, c, "in", 1)
	if n, err := store.Collect(ctx); n != 1 || err != nil {
		t.Fatal("stored again after reopening:", n, err)
	}
	got := store.Find(func(m Stored) bool { return m.Message.Value != "b" })
	if len(got) != 2 || got[0].Message.Value != "a" || got[1].Message.Offset != 2 || got[0].Seen.IsZero() {
		t.Fatal(got)
	}
	bad, err := OpenStore(c, filepath.Join(t.TempDir(), "other"), map[string]int{"nowhere": 1})
	if err != nil {
		t.Fatal(err)
	}
	defer bad.Close()
	if _, err := bad.Collect(ctx); err == nil {
		t.Fatal("collected from a topic that is not there")
	}
}

type number struct{ N int }

var numbers = mq.JSON[number]("number/1", nil)

func TestProxyTimesAnswersAndProbesPass(t *testing.T) {
	c, ctx := start(t)
	proxy := NewProxy("service", "replies")
	run(t, ctx, c, "ask", proxy.Requests)
	run(t, ctx, c, "replies", proxy.Replies)
	double := mq.Activate(numbers, numbers, func(_ context.Context, n number) (number, error) {
		if n.N < 0 {
			return number{}, fmt.Errorf("%w: negative", mq.ErrInvalid)
		}
		return number{2 * n.N}, nil
	})
	run(t, ctx, c, "service", double)

	gateway := mq.NewGateway(c, "ask", numbers, numbers, "answers", 1)
	if got, err := gateway.Ask(ctx, number{4}); err != nil || got.N != 8 {
		t.Fatal(got, err)
	}
	if _, err := gateway.Ask(ctx, number{-1}); !errors.Is(err, mq.ErrFailed) {
		t.Fatal(err)
	}
	s := proxy.Stats()
	if s.Requests != 2 || s.Answers != 2 || s.Failures != 1 || s.Total <= 0 || s.Slowest > s.Total {
		t.Fatal(s)
	}

	prober := Prober[number, number]{
		Gateway: mq.NewGateway(c, "ask", Marked(numbers), numbers, "answers", 1),
		Request: number{21},
		Check: func(n number) error {
			if n.N != 42 {
				return fmt.Errorf("got %d", n.N)
			}
			return nil
		},
	}
	if err := prober.Probe(ctx); err != nil {
		t.Fatal(err)
	}
	prober.Request = number{1}
	if err := prober.Probe(ctx); err == nil {
		t.Fatal("a wrong answer passed")
	}
	short, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	prober.Gateway = mq.NewGateway(c, "checks", Marked(numbers), numbers, "answers", 1)
	if err := prober.Probe(short); err == nil {
		t.Fatal("no answer passed")
	}
}

func TestTestMessagesStayOutOfRealOutput(t *testing.T) {
	handle := SeparateTests(Tap("real", "copies"), "real", "tests")
	for _, test := range []struct {
		headers map[string]string
		want    string
	}{
		{nil, "[real copies]"},
		{map[string]string{TestHeader: "true"}, "[tests copies]"},
	} {
		out, err := handle(t.Context(), broker.Message{Headers: test.headers})
		if err != nil {
			t.Fatal(err)
		}
		var to []string
		for _, m := range out {
			to = append(to, m.Topic)
			if IsTest(broker.Message{Headers: m.Headers}) != (test.headers != nil) {
				t.Error("mark lost or invented:", m)
			}
		}
		if fmt.Sprint(to) != test.want {
			t.Error(to, test.want)
		}
	}
	failing := SeparateTests(func(context.Context, broker.Message) ([]broker.Outgoing, error) {
		return nil, errors.New("no")
	}, "real", "tests")
	if _, err := failing(t.Context(), broker.Message{Headers: map[string]string{TestHeader: "x"}}); err == nil {
		t.Error("error lost")
	}
}

func TestProxyRefusesAnswersItDidNotAskFor(t *testing.T) {
	proxy := NewProxy("s", "r")
	for _, correlation := range []string{"", "plain", "x.eA.id", "1.!.id", "1..id"} {
		_, err := proxy.Replies(t.Context(), broker.Message{Headers: map[string]string{mq.CorrelationHeader: correlation}})
		if !errors.Is(err, mq.ErrInvalid) {
			t.Error(correlation, err)
		}
	}
	// A request that wants no answer passes as it is.
	out, err := proxy.Requests(t.Context(), broker.Message{Value: "v"})
	if err != nil || len(out) != 1 || out[0].Topic != "s" || len(out[0].Headers) != 0 {
		t.Fatal(out, err)
	}
}
