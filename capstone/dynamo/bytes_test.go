package dynamo

import (
	"bytes"
	"fmt"
	"io"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/gobs"
	"github.com/muratcanozdemir/data_structures/capstone/lsm"
	"github.com/muratcanozdemir/data_structures/capstone/vclock"
)

// traffic counts what anti-entropy puts in request and response bodies.
type traffic struct{ requests, bytes int }

type countingBody struct {
	io.ReadCloser
	t *traffic
}

func (b countingBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	b.t.bytes += n
	return n, err
}

type countingWriter struct {
	http.ResponseWriter
	t *traffic
}

func (w countingWriter) Write(p []byte) (int, error) {
	w.t.bytes += len(p)
	return w.ResponseWriter.Write(p)
}

// One round of anti-entropy between two replicas of 20,000 keys, of which b has
// newer values for some. The figures are printed, to be compared across changes.
func TestAntiEntropyBytes(t *testing.T) {
	const keys = 20000
	name := func(i int) string { return fmt.Sprintf("key-%06d", i) }
	version := func(i int, counter uint64) Record {
		return Record{Versions: []Version{{Dot: vclock.Dot{Node: "a", Counter: counter},
			Past: vclock.Clock{"a": counter - 1}, Value: fmt.Appendf(nil, "%0100d", i)}}}
	}
	nodes, count := pair(t, keys, func(_ string, i int) (string, Record) { return name(i), version(i, 1) })
	// The sum of everything a holds for b, or b for a.
	sum := func(id, peer string) []byte {
		nodes[id].mu.Lock()
		defer nodes[id].mu.Unlock()
		return nodes[id].shared[peer].Start()[0].Sum
	}
	for round, differing := range []int{0, 1, 10, 100, 1000} {
		for n := range differing {
			i := n * (keys / differing)
			if err := nodes["b"].store(name(i), version(i, uint64(round)+1), ""); err != nil {
				t.Fatal(err)
			}
		}
		if differing > 0 && bytes.Equal(sum("a", "b"), sum("b", "a")) {
			t.Fatalf("%d keys changed, but the sums agree", differing)
		}
		*count = traffic{}
		if err := nodes["a"].Sync("b"); err != nil {
			t.Fatal(err)
		}
		fmt.Printf("anti-entropy: %d keys, %d differ: %d requests, %d bytes\n",
			keys, differing, count.requests, count.bytes)
		if !bytes.Equal(sum("a", "b"), sum("b", "a")) {
			t.Fatalf("%d differ: replicas disagree", differing)
		}
	}
}

// pair runs two nodes, a and b, that both hold every key, starting from the
// records given. It counts the anti-entropy traffic that reaches them.
func pair(t *testing.T, keys int, record func(id string, i int) (string, Record)) (map[string]*Node, *traffic) {
	t.Helper()
	config := Config{Nodes: map[string]string{}, N: 2, R: 1, W: 1}
	listeners := map[string]net.Listener{}
	for _, id := range []string{"a", "b"} {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		listeners[id], config.Nodes[id] = l, l.Addr().String()
	}
	count := &traffic{}
	nodes := map[string]*Node{}
	for id, l := range listeners {
		dir := t.TempDir()
		fill(t, dir, keys, func(i int) (string, Record) { return record(id, i) })
		node, err := Open(id, dir, config, Options{GossipEvery: time.Hour, SyncEvery: time.Hour})
		if err != nil {
			t.Fatal(err)
		}
		node.client.Timeout = time.Minute // a whole round may be slow under -race
		handler := node.Handler()
		server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			count.requests++
			r.Body = countingBody{r.Body, count}
			handler.ServeHTTP(countingWriter{w, count}, r)
		})}
		go server.Serve(l)
		nodes[id] = node
		t.Cleanup(func() {
			server.Close()
			node.Close()
		})
	}
	return nodes, count
}

// More than fits in one message is carried over to later rounds.
func TestSyncSendsInBatches(t *testing.T) {
	const keys = 12
	nodes, _ := pair(t, keys, func(id string, i int) (string, Record) {
		version := Version{Dot: vclock.Dot{Node: "a", Counter: 1}}
		if id == "a" {
			version.Value, version.Past = make([]byte, maxValue), vclock.Clock{"b": 1}
		} else {
			// b's copies are older, so everything has to travel from a to b.
			version.Dot = vclock.Dot{Node: "b", Counter: 1}
		}
		return fmt.Sprintf("big-%02d", i), Record{Versions: []Version{version}}
	})
	arrived := func() int {
		count := 0
		for i := range keys {
			r, err := nodes["b"].held(fmt.Sprintf("big-%02d", i))
			if err != nil {
				t.Fatal(err)
			}
			if len(r.Values()) == 1 && len(r.Values()[0]) == maxValue {
				count++
			}
		}
		return count
	}
	for round, last := 1, 0; last < keys; round++ {
		if err := nodes["a"].Sync("b"); err != nil {
			t.Fatal(err)
		}
		now := arrived()
		if now <= last || now-last > maxBatch/maxValue+1 {
			t.Fatalf("round %d: %d records arrived, after %d", round, now, last)
		}
		last = now
	}
}

// fill writes records straight into a data directory, before a node opens it.
func fill(t *testing.T, dir string, keys int, record func(int) (string, Record)) {
	t.Helper()
	db, err := lsm.Open(dir, lsm.Options{})
	if err != nil {
		t.Fatal(err)
	}
	var batch []lsm.Op
	for i := range keys {
		key, r := record(i)
		data, err := gobs.Encode(r)
		if err != nil {
			t.Fatal(err)
		}
		batch = append(batch, lsm.Op{Key: dataPrefix + key, Value: data})
		if len(batch) == 1000 || i == keys-1 {
			if err := db.Write(batch...); err != nil {
				t.Fatal(err)
			}
			batch = batch[:0]
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
}
