package broker

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/gobs"
	"github.com/muratcanozdemir/data_structures/capstone/group"
	"github.com/muratcanozdemir/data_structures/capstone/serve"
)

func TestCoordinatorRebalancesAndFencesOldMembers(t *testing.T) {
	var now time.Duration
	clock := func() time.Duration { return now }
	m, index := newCoordinator(10*time.Second, clock), uint64(0)
	run := func(op, member string, generation uint64, partition int, at time.Duration) Assignment {
		index++
		now = at
		data, _ := gobs.Encode(groupCommand{Lapsed: m.lapsed("g/t"), Op: op, Group: "g/t", Member: member, Generation: generation,
			Partition: partition, Partitions: 4, Offset: index})
		result, err := m.Apply(index, data)
		if err != nil {
			t.Fatal(err)
		}
		return result.(Assignment)
	}
	a := run("join", "a", 0, 0, 0)
	b := run("join", "b", 0, 0, time.Second)
	if len(a.Partitions) != 4 || fmt.Sprint(b.Partitions) != "[1 3]" || b.Generation <= a.Generation {
		t.Fatal(a, b)
	}
	if run("commit", "a", a.Generation, 0, 2*time.Second).ok {
		t.Fatal("commit under an old generation accepted")
	}
	a = run("join", "a", 0, 0, 2*time.Second)
	if !run("commit", "a", a.Generation, 0, 3*time.Second).ok || run("commit", "a", a.Generation, 1, 3*time.Second).ok {
		t.Fatal("commit rights do not follow the assignment")
	}
	// b goes silent and a takes over its partitions.
	if got := run("join", "a", 0, 0, 12*time.Second); len(got.Partitions) != 4 || got.Generation <= a.Generation {
		t.Fatal(got)
	}

	snapshot, err := m.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	other := newCoordinator(10*time.Second, clock)
	if err := other.Restore(index, snapshot); err != nil || other.state.Groups["g/t"].Offsets[0] == 0 {
		t.Fatal(err)
	}
}

func TestPartitionDeduplicatesRetriesAndTrims(t *testing.T) {
	p := newPartition(3)
	send := func(index, seq uint64) Receipt {
		data, _ := gobs.Encode(produce{Producer: "x", Seq: seq, Value: fmt.Sprint(seq)})
		result, err := p.Apply(index, data)
		if err != nil {
			t.Fatal(err)
		}
		return result.(Receipt)
	}
	first := send(1, 1)
	if again := send(2, 1); !again.Duplicate || again.Offset != first.Offset {
		t.Fatal(again)
	}
	for seq := uint64(2); seq <= 5; seq++ {
		send(seq+1, seq)
	}
	if !send(7, 2).stale {
		t.Fatal("old sequence number accepted")
	}
	got := p.read(0, 10, nil)
	if len(got) != 3 || got[0].Offset != 2 || got[2].Value != "5" {
		t.Fatal(got)
	}
	snapshot, _ := p.Snapshot()
	q := newPartition(3)
	if err := q.Restore(7, snapshot); err != nil || !reflect.DeepEqual(q.read(3, 10, nil), p.read(3, 10, nil)) {
		t.Fatal(err)
	}
}

type testCluster struct {
	t       *testing.T
	config  Config
	dir     string
	servers map[string]func()
}

func (c *testCluster) start(id string, l net.Listener) {
	s, err := Open(id, filepath.Join(c.dir, id), c.config,
		Options{Raft: group.Options{Tick: 20 * time.Millisecond, SnapshotEvery: 8}})
	if err != nil {
		c.t.Fatal(err)
	}
	server := &http.Server{Handler: s.Handler()}
	go server.Serve(l)
	c.servers[id] = func() { server.Close(); s.Close() }
}

// call retries on any node until the cluster gives a definite answer.
func (c *testCluster) call(method, path string, body, into any) int {
	c.t.Helper()
	data, _ := json.Marshal(body)
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		for id := range c.servers {
			request, _ := http.NewRequest(method, "http://"+c.config.Nodes[id]+path, bytes.NewReader(data))
			response, err := http.DefaultClient.Do(request)
			if err != nil {
				continue
			}
			status := response.StatusCode
			if status == 200 || status == 409 || status == 429 {
				if into != nil {
					json.NewDecoder(response.Body).Decode(into)
				}
				response.Body.Close()
				return status
			}
			response.Body.Close()
		}
	}
	c.t.Fatalf("no answer to %s %s", method, path)
	return 0
}

func TestClusterKeepsOrderThroughLossAndRestart(t *testing.T) {
	c := &testCluster{t: t, dir: t.TempDir(), servers: map[string]func(){},
		config: Config{Nodes: map[string]string{}, Topics: map[string]int{"jobs": 3}}}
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

	partition := -1
	seq := 0
	produceOne := func() {
		t.Helper()
		seq++
		var receipt Receipt
		c.call("POST", "/topics/jobs/messages",
			map[string]any{"producer": "p", "seq": seq, "key": "k", "value": fmt.Sprint(seq)}, &receipt)
		if partition >= 0 && receipt.Partition != partition || receipt.Offset != uint64(seq-1) {
			t.Fatalf("message %d: %+v", seq, receipt)
		}
		partition = receipt.Partition
	}
	for range 12 {
		produceOne()
	}
	c.servers["b1"]()
	delete(c.servers, "b1")
	for range 12 {
		produceOne()
	}
	l, err := serve.Relisten(c.config.Nodes["b1"], 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	c.start("b1", l) // catches up from a snapshot
	c.servers["b2"]()
	delete(c.servers, "b2")
	for range 12 {
		produceOne()
	}

	var messages []Message
	c.call("GET", fmt.Sprintf("/topics/jobs/partitions/%d?offset=0", partition), nil, &messages)
	if len(messages) != seq {
		t.Fatalf("%d messages, want %d", len(messages), seq)
	}
	for i, m := range messages {
		if m.Offset != uint64(i) || m.Value != fmt.Sprint(i+1) {
			t.Fatalf("position %d: %+v", i, m)
		}
	}

	// A producer may name the partition, whatever the key would have chosen.
	other := (partition + 1) % 3
	var receipt Receipt
	c.call("POST", "/topics/jobs/messages", map[string]any{"partition": other, "key": "k", "value": "there"}, &receipt)
	if receipt.Partition != other || receipt.Offset != 0 {
		t.Fatalf("%+v", receipt)
	}

	// Headers come back with the message; an expired one comes back only if
	// asked for.
	third := (partition + 2) % 3
	c.call("POST", "/topics/jobs/messages", map[string]any{"partition": third, "value": "brief", "ttl_ms": 1}, nil)
	c.call("POST", "/topics/jobs/messages",
		map[string]any{"partition": third, "value": "kept", "headers": map[string]string{FormatHeader: "text/1"}}, nil)
	time.Sleep(10 * time.Millisecond)
	var fresh, all []Message
	c.call("GET", fmt.Sprintf("/topics/jobs/partitions/%d", third), nil, &fresh)
	c.call("GET", fmt.Sprintf("/topics/jobs/partitions/%d?expired=include", third), nil, &all)
	if len(fresh) != 1 || fresh[0].Headers[FormatHeader] != "text/1" || len(all) != 2 || all[0].Expires == 0 {
		t.Fatal(fresh, all)
	}

	// The names the broker sends its own messages under are not for clients.
	response, err := http.Post("http://"+c.config.Nodes["b1"]+"/topics/jobs/messages", "application/json",
		strings.NewReader(`{"producer":"broker/tx","seq":99,"value":"x"}`))
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusBadRequest && response.StatusCode != http.StatusTemporaryRedirect {
		t.Fatal(response.Status)
	}

	var a Assignment
	c.call("POST", "/groups/workers/topics/jobs/join", map[string]any{"member": "w1"}, &a)
	if len(a.Partitions) != 3 {
		t.Fatal(a)
	}
	c.call("POST", "/groups/workers/topics/jobs/commit",
		map[string]any{"member": "w1", "generation": a.Generation, "partition": partition, "offset": seq}, nil)
	offsets := map[int]uint64{}
	c.call("GET", "/groups/workers/topics/jobs/offsets", nil, &offsets)
	if offsets[partition] != uint64(seq) {
		t.Fatal(offsets)
	}
}

// A producer that restarts and counts from 1 again must hear about it, not be
// told that its new message is already stored.
func TestReusedSequenceIsRefused(t *testing.T) {
	p := newPartition(10)
	var got Receipt
	for index, value := range []string{"before restart", "after restart"} {
		data, _ := gobs.Encode(produce{Producer: "x", Seq: 1, Value: value})
		result, err := p.Apply(uint64(index+1), data)
		if err != nil {
			t.Fatal(err)
		}
		got = result.(Receipt)
	}
	if got.Duplicate && !got.stale {
		t.Fatal("a different message was silently dropped as a duplicate")
	}
}

func TestForgetsProducersWithTrimmedMessages(t *testing.T) {
	p := newPartition(10)
	for i := range 500 {
		data, _ := gobs.Encode(produce{Producer: fmt.Sprint(i), Seq: 1, Value: "v"})
		if _, err := p.Apply(uint64(i+1), data); err != nil {
			t.Fatal(err)
		}
	}
	if n := len(p.state.Producers); n > 20 {
		t.Fatalf("remembering %d producers for %d messages", n, len(p.state.Messages))
	}
	if _, ok := p.state.Producers["499"]; !ok {
		t.Fatal("forgot a producer whose message is retained")
	}
}

// A message with a time to live stops being delivered when it runs out, and a
// run of such messages does not hide what follows them.
func TestExpiredMessagesAreLeftOut(t *testing.T) {
	p := newPartition(10)
	send := func(index uint64, c produce) Receipt {
		data, _ := gobs.Encode(c)
		result, err := p.Apply(index, data)
		if err != nil {
			t.Fatal(err)
		}
		return result.(Receipt)
	}
	short := produce{Producer: "x", Seq: 1, Value: "short", TTL: 100, At: 1000}
	send(1, short)
	short.At = 5000 // the leader stamps a retry anew
	if got := send(2, short); !got.Duplicate {
		t.Fatal(got)
	}
	for _, other := range []produce{
		{Producer: "x", Seq: 1, Value: "short"},
		{Producer: "x", Seq: 1, Value: "short", TTL: 100, Headers: map[string]string{FormatHeader: "text/1"}},
	} {
		if got := send(3, other); !got.stale {
			t.Fatal("a different message passed for a retry:", got)
		}
	}
	send(4, produce{Value: "long", Headers: map[string]string{FormatHeader: "text/1"}})

	now := time.UnixMilli(1100)
	got := p.read(0, 1, func(m Message) bool { return !m.Expired(now) })
	if len(got) != 1 || got[0].Value != "long" || got[0].Offset != 1 || got[0].Headers[FormatHeader] != "text/1" {
		t.Fatal(got)
	}
	if all := p.read(0, 10, nil); len(all) != 2 || all[0].Expires != 1100 || all[0].Expired(time.UnixMilli(1099)) {
		t.Fatal(all)
	}
}

func TestHeadersAndTimeToLiveAreBounded(t *testing.T) {
	many := map[string]string{}
	for i := range maxHeaders + 1 {
		many[fmt.Sprint(i)] = ""
	}
	for _, bad := range []struct {
		headers map[string]string
		ttl     int64
	}{
		{many, 0},
		{map[string]string{"": "x"}, 0},
		{map[string]string{"x": strings.Repeat("y", maxHeaderBytes)}, 0},
		{nil, -1},
		{nil, maxTTL + 1},
	} {
		if checkExtras(bad.headers, bad.ttl) == nil {
			t.Error("accepted", len(bad.headers), bad.ttl)
		}
	}
	if err := checkExtras(map[string]string{"a": "b"}, maxTTL); err != nil {
		t.Error(err)
	}
}

func TestPurgeRemovesOldMessagesAndKeepsNumbering(t *testing.T) {
	p := newPartition(10)
	apply := func(index uint64, c produce) any {
		t.Helper()
		data, _ := gobs.Encode(c)
		result, err := p.Apply(index, data)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	for i := range 5 {
		apply(uint64(i+1), produce{Value: fmt.Sprint(i)})
	}
	before := uint64(2)
	if got := apply(6, produce{Purge: &purge{&before}}).(Purged); got != (Purged{2, 2}) {
		t.Fatal(got)
	}
	// Again, or further back, does nothing; past the end stops at the end.
	if got := apply(7, produce{Purge: &purge{&before}}).(Purged); got != (Purged{0, 2}) {
		t.Fatal(got)
	}
	if got := apply(8, produce{Purge: &purge{}}).(Purged); got != (Purged{3, 5}) {
		t.Fatal(got)
	}
	if got := apply(9, produce{Value: "next"}).(Receipt); got.Offset != 5 {
		t.Fatal(got)
	}
	if got := p.read(0, 10, nil); len(got) != 1 || got[0].Value != "next" {
		t.Fatal(got)
	}
}

func TestATopicWithAFormatTakesOnlyThat(t *testing.T) {
	s := &Server{config: Config{Topics: map[string]int{"typed": 1, "any": 1}, Formats: map[string]string{"typed": "order/1"}}}
	of := func(format string) map[string]string { return map[string]string{FormatHeader: format} }
	if s.checkFormat("typed", of("order/1")) != nil || s.checkFormat("any", nil) != nil {
		t.Error("refused what fits")
	}
	if s.checkFormat("typed", nil) == nil || s.checkFormat("typed", of("order/2")) == nil {
		t.Error("took another format")
	}
	for _, send := range []Transaction{{Producer: "p", Seq: 1, Messages: []Outgoing{{Topic: "typed", Headers: of("x/1")}}}} {
		if s.checkTransaction(send) == nil {
			t.Error("a transaction put another format in")
		}
	}
	for name, config := range map[string]Config{
		"no such topic": {Formats: map[string]string{"nowhere": "a/1"}},
		"dead letters":  {Topics: map[string]int{"dead": 1}, DeadLetter: "dead", Formats: map[string]string{"dead": "a/1"}},
		"no format":     {Topics: map[string]int{"t": 1}, Formats: map[string]string{"t": ""}},
	} {
		config.Nodes = map[string]string{"b1": "127.0.0.1:0"}
		if _, err := Open("b1", t.TempDir(), config, Options{}); err == nil {
			t.Error(name, "accepted")
		}
	}
}
