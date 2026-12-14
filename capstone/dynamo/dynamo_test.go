package dynamo

import (
	"fmt"
	"math/rand/v2"
	"net"
	"net/http"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/vclock"
)

// network runs real nodes on localhost and can split them into sides.
type network struct {
	mu    sync.Mutex
	side  map[string]int
	nodes map[string]*Node
}

func (nw *network) blocked(a, b string) bool {
	nw.mu.Lock()
	defer nw.mu.Unlock()
	return nw.side[a] != nw.side[b]
}

func (nw *network) split(minority ...string) {
	nw.mu.Lock()
	defer nw.mu.Unlock()
	clear(nw.side)
	for _, id := range minority {
		nw.side[id] = 1
	}
}

// settle runs repair until nothing is left to do.
func (nw *network) settle(t *testing.T) {
	t.Helper()
	time.Sleep(300 * time.Millisecond) // let gossip see everyone again
	for range 2 {
		for id, node := range nw.nodes {
			node.DeliverHints()
			for peer := range nw.nodes {
				if peer != id {
					if err := node.Sync(peer); err != nil {
						t.Fatal(err)
					}
				}
			}
		}
	}
}

func start(t *testing.T) *network {
	nw := &network{side: map[string]int{}, nodes: map[string]*Node{}}
	config := Config{Nodes: map[string]string{}}
	listeners := map[string]net.Listener{}
	for i := 1; i <= 5; i++ {
		id := fmt.Sprintf("n%d", i)
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		listeners[id], config.Nodes[id] = l, l.Addr().String()
	}
	for id, l := range listeners {
		// Background sync is effectively off, so tests control repair.
		node, err := Open(id, t.TempDir(), config, Options{
			GossipEvery: 25 * time.Millisecond, SyncEvery: time.Hour, Blocked: nw.blocked})
		if err != nil {
			t.Fatal(err)
		}
		server := &http.Server{Handler: node.Handler()}
		go server.Serve(l)
		nw.nodes[id] = node
		t.Cleanup(func() {
			server.Close()
			node.Close()
		})
	}
	return nw
}

func values(t *testing.T, node *Node, key string) ([]string, vclock.Clock) {
	t.Helper()
	record, err := node.Get(key)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, v := range record.Values() {
		out = append(out, string(v))
	}
	slices.Sort(out)
	return out, record.Context()
}

func put(t *testing.T, node *Node, key, value string, past vclock.Clock) {
	t.Helper()
	if _, err := node.Put(key, []byte(value), false, past); err != nil {
		t.Fatal(err)
	}
}

func TestWriteReadOverwriteDelete(t *testing.T) {
	nw := start(t)
	put(t, nw.nodes["n1"], "k", "one", nil)
	got, context := values(t, nw.nodes["n4"], "k")
	if !slices.Equal(got, []string{"one"}) {
		t.Fatal(got)
	}
	put(t, nw.nodes["n2"], "k", "two", context)
	got, context = values(t, nw.nodes["n5"], "k")
	if !slices.Equal(got, []string{"two"}) {
		t.Fatal(got)
	}
	if _, err := nw.nodes["n3"].Put("k", nil, true, context); err != nil {
		t.Fatal(err)
	}
	if got, _ = values(t, nw.nodes["n1"], "k"); len(got) != 0 {
		t.Fatal(got)
	}
}

// Two writers using the same context through the same node must both survive.
func TestConcurrentWritesThroughOneNode(t *testing.T) {
	nw := start(t)
	node := nw.nodes["n1"]
	put(t, node, "k", "base", nil)
	_, context := values(t, node, "k")
	put(t, node, "k", "alice", context)
	put(t, node, "k", "bob", context)
	got, context := values(t, node, "k")
	if !slices.Equal(got, []string{"alice", "bob"}) {
		t.Fatal(got)
	}
	put(t, node, "k", "merged", context)
	if got, _ = values(t, node, "k"); !slices.Equal(got, []string{"merged"}) {
		t.Fatal(got)
	}
}

func TestStaysWritableWhilePartitioned(t *testing.T) {
	nw := start(t)
	put(t, nw.nodes["n1"], "cart", "empty", nil)
	_, context := values(t, nw.nodes["n1"], "cart")

	nw.split("n1", "n2")
	time.Sleep(400 * time.Millisecond) // gossip notices
	put(t, nw.nodes["n1"], "cart", "apples", context)
	put(t, nw.nodes["n3"], "cart", "pears", context)
	for range 3 {
		if _, err := nw.nodes["n1"].Add("visits", 1); err != nil {
			t.Fatal(err)
		}
		if _, err := nw.nodes["n3"].Add("visits", 1); err != nil {
			t.Fatal(err)
		}
	}

	nw.split()
	nw.settle(t)
	for id, node := range nw.nodes {
		if got, _ := values(t, node, "cart"); !slices.Equal(got, []string{"apples", "pears"}) {
			t.Fatalf("%s sees %v", id, got)
		}
		record, err := node.Get("visits")
		if err != nil || record.Counter.Value() != 6 {
			t.Fatalf("%s: counter %v, %v", id, record.Counter, err)
		}
	}
}

// Every replica must end up with the same record for every key.
func TestReplicasConverge(t *testing.T) {
	nw := start(t)
	rng := rand.New(rand.NewPCG(1, 2))
	ids := []string{"n1", "n2", "n3", "n4", "n5"}
	keys := map[string]bool{}
	for round := range 4 {
		nw.split(ids[rng.IntN(5)], ids[rng.IntN(5)])
		time.Sleep(300 * time.Millisecond)
		for i := range 15 {
			key := fmt.Sprintf("k%d", rng.IntN(10))
			keys[key] = true
			// A write may miss its quorum; whatever was stored must still converge.
			nw.nodes[ids[rng.IntN(5)]].Put(key, fmt.Appendf(nil, "%d-%d", round, i), false, nil)
		}
	}
	nw.split()
	nw.settle(t)
	for key := range keys {
		var want [32]byte
		for i, id := range nw.nodes[ids[0]].replicas(key) {
			node := nw.nodes[id]
			node.mu.Lock()
			record, err := node.load(dataPrefix + key)
			node.mu.Unlock()
			if err != nil {
				t.Fatal(err)
			}
			if i == 0 {
				want = record.digest()
			} else if record.digest() != want {
				t.Fatalf("replicas of %s differ at %s", key, id)
			}
		}
	}
}

func TestMergeIsOrderIndependent(t *testing.T) {
	version := func(node string, n uint64, past vclock.Clock) Record {
		return Record{Versions: []Version{{Dot: vclock.Dot{Node: node, Counter: n}, Past: past, Value: []byte(node)}}}
	}
	a := version("a", 1, nil)
	b := version("b", 1, vclock.Clock{"a": 1})
	c := version("c", 1, vclock.Clock{"a": 1})
	want := Merge(Merge(a, b), c).digest()
	for _, got := range []Record{Merge(a, Merge(b, c)), Merge(c, Merge(b, a)), Merge(Merge(b, c), Merge(a, a))} {
		if got.digest() != want || len(got.Versions) != 2 {
			t.Fatalf("%+v", got)
		}
	}
}

// The context a write returns stands for what its writer had seen and the write
// itself, not for another value that went through the same node.
func TestWriteContextDoesNotCoverTheUnseen(t *testing.T) {
	node := start(t).nodes["n1"]
	put := func(value string, past vclock.Clock) vclock.Clock {
		next, err := node.Put("k", []byte(value), false, past)
		if err != nil {
			t.Fatal(err)
		}
		return next
	}
	put("a", nil)      // one client
	b := put("b", nil) // another, which has not read
	put("c", b)        // it replaces its own value only
	d := put("d", nil) // a third
	put("e", d)
	record, err := node.Get("k")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, v := range record.Values() {
		got = append(got, string(v))
	}
	slices.Sort(got)
	if want := []string{"a", "c", "e"}; !slices.Equal(got, want) {
		t.Errorf("values %v, want %v", got, want)
	}
}
