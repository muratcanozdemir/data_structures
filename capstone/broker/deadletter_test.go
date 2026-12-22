package broker

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/gobs"
)

func TestSweepBuriesOnceAndForgetsWhatArrived(t *testing.T) {
	p := newPartition(3)
	index := uint64(0)
	apply := func(c produce) {
		t.Helper()
		index++
		data, _ := gobs.Encode(c)
		if _, err := p.Apply(index, data); err != nil {
			t.Fatal(err)
		}
	}
	apply(produce{Value: "a", TTL: 10, At: 100})
	apply(produce{Value: "b"})
	apply(produce{Value: "c", TTL: 1000, At: 100})

	dying, expired := p.unburied(time.UnixMilli(200))
	if len(dying) != 0 || !reflect.DeepEqual(expired, []uint64{0}) {
		t.Fatal(dying, expired)
	}
	// Offsets that have not expired, or are not held, are not buried, and one
	// is not buried twice.
	for range 2 {
		apply(produce{Sweep: &sweep{Bury: []uint64{0, 1, 2, 7}}, At: 200})
	}
	dying, expired = p.unburied(time.UnixMilli(200))
	if len(dying) != 1 || dying[0].Number != 1 || dying[0].Message.Value != "a" || expired != nil {
		t.Fatal(dying, expired)
	}

	// The copy and the count survive a snapshot and the original's trimming.
	apply(produce{Value: "d"})
	snapshot, err := p.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	q := newPartition(3)
	if err := q.Restore(index, snapshot); err != nil || len(q.state.Dying) != 1 || q.state.Dead != 1 || len(q.state.Buried) != 0 {
		t.Fatal(err, q.state)
	}

	apply(produce{Sweep: &sweep{Buried: 1}})
	if dying, expired = p.unburied(time.UnixMilli(200)); dying != nil || expired != nil {
		t.Fatal(dying, expired)
	}
	apply(produce{Sweep: &sweep{Bury: []uint64{2}}, At: 5000})
	if dying, _ = p.unburied(time.UnixMilli(5000)); len(dying) != 1 || dying[0].Number != 2 {
		t.Fatal(dying)
	}
}

func TestAFullMessageCanStillBeMoved(t *testing.T) {
	headers := map[string]string{ReasonHeader: Expired, OriginHeader: "t/0/1"}
	for i := range maxHeaders {
		headers[fmt.Sprint(i)] = ""
	}
	if err := checkExtras(headers, 0); err != nil {
		t.Fatal(err)
	}
	headers[ReasonHeader] = strings.Repeat("x", maxMoveHeader+1)
	if checkExtras(headers, 0) == nil {
		t.Fatal("accepted an oversized reason")
	}
}

func TestDeadLetterTopicMustExist(t *testing.T) {
	config := Config{Nodes: map[string]string{"b1": "127.0.0.1:0"}, Topics: map[string]int{"jobs": 1}, DeadLetter: "nowhere"}
	if _, err := Open("b1", t.TempDir(), config, Options{}); err == nil {
		t.Fatal("accepted")
	}
}

func TestExpiredMessagesMoveToTheDeadLetterTopic(t *testing.T) {
	c := &testCluster{t: t, dir: t.TempDir(), servers: map[string]func(){},
		config: Config{Nodes: map[string]string{}, Topics: map[string]int{"jobs": 2, "dead": 2}, DeadLetter: "dead"}}
	listeners := map[string]net.Listener{}
	for i := 1; i <= 3; i++ {
		id := fmt.Sprintf("b%d", i)
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		listeners[id], c.config.Nodes[id] = l, l.Addr().String()
	}
	for id, l := range listeners {
		c.start(id, l)
	}
	t.Cleanup(func() {
		for _, stop := range c.servers {
			stop()
		}
	})

	const brief = 20
	for i := range brief {
		c.call("POST", "/topics/jobs/messages", map[string]any{"key": fmt.Sprint(i), "value": fmt.Sprint(i),
			"ttl_ms": 1, "headers": map[string]string{"kind": "brief"}}, nil)
	}
	// One that expires later, in the dead letter topic's own partitions too,
	// stays there.
	c.call("POST", "/topics/dead/messages", map[string]any{"value": "own", "ttl_ms": 1}, nil)
	dead := func() (out []Message) {
		for p := range 2 {
			var some []Message
			c.call("GET", fmt.Sprintf("/topics/dead/partitions/%d?expired=include", p), nil, &some)
			out = append(out, some...)
		}
		return out
	}
	var got []Message
	for deadline := time.Now().Add(20 * time.Second); len(got) < brief+1 && time.Now().Before(deadline); {
		time.Sleep(100 * time.Millisecond)
		got = dead()
	}
	time.Sleep(1500 * time.Millisecond) // another sweep moves nothing twice
	got = dead()
	if len(got) != brief+1 {
		t.Fatalf("%d dead letters, want %d", len(got), brief+1)
	}
	seen := map[string]bool{}
	for _, m := range got {
		if m.Value == "own" {
			continue
		}
		if m.Expires != 0 || m.Headers[ReasonHeader] != Expired || m.Headers["kind"] != "brief" ||
			!strings.HasPrefix(m.Headers[OriginHeader], "jobs/") || seen[m.Value] {
			t.Fatalf("%+v", m)
		}
		seen[m.Value] = true
	}

	// Forwarding: stored once for one number, and refused for good when it can
	// never be taken.
	ctx := context.Background()
	m := Forwarded{Producer: "f", Seq: 1, Value: "once"}
	for _, address := range c.config.Nodes {
		if err := Forward(ctx, nil, address, "jobs", m); err != nil {
			t.Fatal(err)
		}
	}
	for topic, bad := range map[string]Forwarded{"nowhere": m, "jobs": {Headers: map[string]string{"": "x"}}} {
		if err := Forward(ctx, http.DefaultClient, c.config.Nodes["b1"], topic, bad); !errors.Is(err, errRefused) {
			t.Fatal(topic, err)
		}
	}
	stored := 0
	for p := range 2 {
		var some []Message
		c.call("GET", fmt.Sprintf("/topics/jobs/partitions/%d", p), nil, &some)
		for _, m := range some {
			if m.Value == "once" {
				stored++
			}
		}
	}
	if stored != 1 {
		t.Fatal("stored", stored)
	}
}
