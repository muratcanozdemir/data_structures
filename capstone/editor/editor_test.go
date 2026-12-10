package editor

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/vclock"
)

func open(t *testing.T, dir string) *Store {
	t.Helper()
	store, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	return store
}

func insert(replica string, n, at uint64, ref *vclock.Dot) Op {
	return Op{Replica: replica, N: n, Time: at, Ref: ref, Char: "x"}
}

func exchange(t *testing.T, store *Store, in Message) Message {
	t.Helper()
	out, err := store.Exchange("doc", in)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestStoreKeepsOnlyApplicableOperations(t *testing.T) {
	store := open(t, t.TempDir())
	first := insert("a", 1, 1, nil)
	exchange(t, store, Message{Ops: []Op{first}})
	missing := &vclock.Dot{Node: "b", Counter: 1}
	here := &vclock.Dot{Node: "a", Counter: 1}
	for name, op := range map[string]Op{
		"gap":            insert("a", 3, 3, here),
		"unknown parent": insert("a", 2, 2, missing),
		"time not after": insert("a", 2, 1, here),
		"two characters": {Replica: "a", N: 2, Time: 2, Char: "xy"},
		"delete nothing": {Replica: "a", N: 2, Time: 2, Delete: true},
		"bad name":       insert("a b", 1, 1, nil),
		"huge time":      insert("a", 2, maxTime+1, here),
		"zero parent":    insert("a", 2, 2, &vclock.Dot{Node: "a"}),
	} {
		if got := exchange(t, store, Message{Ops: []Op{op}}).Clock["a"]; got != 1 {
			t.Errorf("%s was accepted", name)
		}
	}
	remove := Op{Replica: "a", N: 2, Time: 2, Ref: here, Delete: true}
	after := insert("a", 3, 3, &vclock.Dot{Node: "a", Counter: 2})
	if got := exchange(t, store, Message{Ops: []Op{remove, after}}).Clock["a"]; got != 2 {
		t.Errorf("typing after a deletion operation was accepted: clock %d", got)
	}
}

func TestStoreAnswersWithWhatIsMissingAndSurvivesRestart(t *testing.T) {
	dir := t.TempDir()
	store := open(t, dir)
	ops := []Op{insert("a", 1, 1, nil), insert("b", 1, 1, nil), insert("a", 2, 2, nil)}
	if out := exchange(t, store, Message{Ops: ops}); len(out.Ops) != 3 {
		t.Fatalf("sent %d to a replica that claims nothing", len(out.Ops))
	}
	exchange(t, store, Message{Ops: ops}) // repeats change nothing
	store.Close()

	again := open(t, dir)
	out := exchange(t, again, Message{Clock: vclock.Clock{"a": 1}})
	if len(out.Ops) != 2 || out.Clock["a"] != 2 || out.Clock["b"] != 1 {
		t.Fatalf("after restart: %+v", out)
	}
}

// cluster starts three servers that know each other but gossip only when told.
func cluster(t *testing.T) (nodes []*Node, urls []string) {
	t.Helper()
	names := []string{"e1", "e2", "e3"}
	var servers []*httptest.Server
	peers := map[string]string{}
	for _, name := range names {
		server := httptest.NewUnstartedServer(nil)
		t.Cleanup(server.Close)
		servers = append(servers, server)
		peers[name] = "http://" + server.Listener.Addr().String()
	}
	for i, name := range names {
		others := map[string]string{}
		for peer, url := range peers {
			if peer != name {
				others[peer] = url
			}
		}
		node := NewNode(name, open(t, t.TempDir()), others)
		servers[i].Config.Handler = node.Handler()
		servers[i].Start()
		nodes = append(nodes, node)
		urls = append(urls, servers[i].URL)
	}
	return nodes, urls
}

func gossipUntilLevel(t *testing.T, nodes []*Node, count uint64) {
	t.Helper()
	for range 100 {
		level := true
		for _, node := range nodes {
			node.Gossip(context.Background()) // peers that are down just fail
			level = level && node.store.Clocks()["doc"]["a"] == count
		}
		if level {
			return
		}
	}
	t.Fatal("the servers did not converge")
}

func TestGossipSpreadsMoreThanOneBatch(t *testing.T) {
	nodes, _ := cluster(t)
	var ops []Op
	for n := range uint64(2*batch + 10) {
		ops = append(ops, insert("a", n+1, n+1, nil))
	}
	for from := 0; from < len(ops); from += batch {
		exchange(t, nodes[0].store, Message{Ops: ops[from:min(from+batch, len(ops))]})
	}
	gossipUntilLevel(t, nodes, uint64(len(ops)))
}

func TestOnlyJSONIsAccepted(t *testing.T) {
	_, urls := cluster(t)
	response, err := http.Post(urls[0]+"/docs/doc", "text/plain", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusUnsupportedMediaType {
		t.Fatalf("a form from another site got %s", response.Status)
	}
}

// The CRDT runs in browsers, so its tests are in JavaScript and run from here.
func node(t *testing.T, args ...string) {
	t.Helper()
	if _, err := exec.LookPath("node"); err != nil {
		if os.Getenv("CI") != "" {
			t.Fatal("node is needed in CI")
		}
		t.Skip("node is not installed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if out, err := exec.CommandContext(ctx, "node", args...).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

func TestSequenceCRDT(t *testing.T) {
	node(t, "--test", "testdata/crdt.test.mjs")
}

func TestBrowsersThroughDifferentServers(t *testing.T) {
	nodes, urls := cluster(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	for _, n := range nodes {
		go n.Run(ctx, 10*time.Millisecond)
	}
	node(t, append([]string{"testdata/servers.mjs"}, urls...)...)
}
