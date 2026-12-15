package lockd

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/serve"
)

func TestTable(t *testing.T) {
	var now time.Duration
	locks := newTable(func() time.Duration { return now })
	slot := uint64(0)
	run := func(op, owner string, token uint64) Result {
		slot++
		return locks.apply(slot, Command{Op: op, Name: "db", Owner: owner, Token: token,
			TTL: 10 * time.Second, Lapsed: locks.lapsed()})
	}
	alice := run(Acquire, "alice", 0)
	now = 9 * time.Second
	if !alice.OK || run(Acquire, "bob", 0).OK {
		t.Fatal("lock not exclusive")
	}
	stale := locks.lapsed()
	now = 10 * time.Second
	due := locks.lapsed()
	if len(stale) != 0 || len(due) != 1 {
		t.Fatal(stale, due)
	}
	if run(Renew, "alice", alice.Token).OK {
		t.Fatal("lapsed holder renewed")
	}
	bob := run(Acquire, "bob", 0)
	if !bob.OK || bob.Token <= alice.Token {
		t.Fatalf("expired lock: %+v", bob)
	}
	// A lapse judged before a renewal does not end the renewed lease.
	now += 10 * time.Second
	old := locks.lapsed()
	slot++
	locks.apply(slot, Command{Op: Renew, Name: "db", Owner: "bob", Token: bob.Token, TTL: 10 * time.Second})
	slot++
	if locks.apply(slot, Command{Op: Acquire, Name: "db", Owner: "carol", TTL: time.Second, Lapsed: old}).OK {
		t.Fatal("a renewed lease was ended")
	}

	// A node that restores a snapshot cannot tell how much of a lease has passed.
	data, err := locks.snapshot()
	if err != nil {
		t.Fatal(err)
	}
	now += time.Hour
	restored, err := restoreTable(data, func() time.Duration { return now })
	if err != nil || len(restored.lapsed()) != 0 {
		t.Fatal(err, restored.lapsed())
	}
	now += 10 * time.Second
	if len(restored.lapsed()) != 1 {
		t.Fatal("the lease never ran out")
	}
}

func TestServiceSurvivesLeaderLossAndTokensGrow(t *testing.T) {
	config := Config{Nodes: map[string]string{}}
	listeners := map[string]net.Listener{}
	for i := 1; i <= 3; i++ {
		id := fmt.Sprintf("l%d", i)
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		listeners[id], config.Nodes[id] = l, l.Addr().String()
	}
	dir := t.TempDir()
	stop := map[string]func(){}
	servers := map[string]*Server{}
	start := func(id string, l net.Listener) {
		s, err := Open(id, filepath.Join(dir, id), config,
			Options{Tick: 20 * time.Millisecond, SnapshotEvery: 5})
		if err != nil {
			t.Fatal(err)
		}
		server := &http.Server{Handler: s.Handler()}
		go server.Serve(l)
		servers[id], stop[id] = s, func() { server.Close(); s.Close() }
	}
	for id, l := range listeners {
		start(id, l)
	}
	t.Cleanup(func() {
		for _, f := range stop {
			f()
		}
	})

	call := func(owner, op string, token uint64) Result {
		t.Helper()
		body := fmt.Sprintf(`{"op":%q,"owner":%q,"token":%d,"ttl_ms":60000}`, op, owner, token)
		for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
			for id := range stop {
				response, err := http.Post("http://"+config.Nodes[id]+"/locks/db", "application/json",
					strings.NewReader(body))
				if err != nil {
					continue
				}
				var result Result
				status := response.StatusCode
				json.NewDecoder(response.Body).Decode(&result)
				response.Body.Close()
				if status == 200 || status == 409 {
					return result
				}
			}
		}
		t.Fatal("no answer")
		return Result{}
	}

	first := call("alice", Acquire, 0)
	if !first.OK || call("bob", Acquire, 0).OK {
		t.Fatalf("first %+v", first)
	}
	stop["l1"]() // the preferred leader
	delete(stop, "l1")
	if got := call("bob", Acquire, 0); got.OK || got.Holder != "alice" {
		t.Fatalf("the grant was lost with the leader: %+v", got)
	}
	if !call("alice", Release, first.Token).OK {
		t.Fatal("release failed")
	}
	second := call("bob", Acquire, 0)
	if !second.OK || second.Token <= first.Token {
		t.Fatalf("token did not grow: %d then %d", first.Token, second.Token)
	}

	for range 20 {
		call("bob", Renew, second.Token)
	}
	l, err := serve.Relisten(config.Nodes["l1"], 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	start("l1", l)
	for deadline := time.Now().Add(15 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		s := servers["l1"]
		s.mu.Lock()
		slot, held := s.node.SnapshotSlot(), s.table.locks["db"]
		s.mu.Unlock()
		if slot > 0 && held.Owner == "bob" && held.Token == second.Token {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("l1 did not catch up: slot %d, %+v", slot, held)
		}
	}
}

func TestFenceStopsAHolderThatSlept(t *testing.T) {
	var now time.Duration
	locks, resource, written := newTable(func() time.Duration { return now }), Fence{}, ""
	grant := func(slot uint64, owner string) Result {
		return locks.apply(slot, Command{Op: Acquire, Name: "file", Owner: owner,
			TTL: time.Second, Lapsed: locks.lapsed()})
	}
	alice := grant(1, "alice")
	// alice pauses for longer than the lease and does not know it lapsed.
	now = time.Minute
	bob := grant(2, "bob")
	if !resource.Do(bob.Token, func() { written = "bob" }) {
		t.Fatal("holder refused")
	}
	if resource.Do(alice.Token, func() { written = "alice" }) || written != "bob" {
		t.Fatal("a stale holder wrote")
	}
}

// A node cut off from the rest campaigns over and over. When it returns, its
// high ballot unseats the leader. The others must notice that nobody leads any
// more, although the old leader is still running.
func TestRecoversWhenAReturningNodeUnseatsTheLeader(t *testing.T) {
	var cut atomic.Value // the ID of the isolated node
	cut.Store("")
	blocked := func(from, to string) bool { id := cut.Load().(string); return from != to && from == id }

	config := Config{Nodes: map[string]string{}}
	listeners := map[string]net.Listener{}
	for _, id := range []string{"l1", "l2", "l3"} {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		listeners[id], config.Nodes[id] = l, l.Addr().String()
	}
	dir, servers := t.TempDir(), map[string]*Server{}
	for id, l := range listeners {
		s, err := Open(id, filepath.Join(dir, id), config, Options{Tick: 10 * time.Millisecond, Blocked: blocked})
		if err != nil {
			t.Fatal(err)
		}
		server := &http.Server{Handler: s.Handler()}
		go server.Serve(l)
		servers[id] = s
		t.Cleanup(func() { server.Close(); s.Close() })
	}
	leader := func(ids ...string) string {
		t.Helper()
		for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			for _, id := range ids {
				s := servers[id]
				s.mu.Lock()
				leads := s.node.IsLeader()
				s.mu.Unlock()
				if leads {
					return id
				}
			}
		}
		t.Fatalf("no leader among %v", ids)
		return ""
	}

	leader("l1", "l2", "l3")
	cut.Store("l1")
	leader("l2", "l3") // l2 takes over
	cut.Store("")
	time.Sleep(500 * time.Millisecond) // l1 now follows l2
	cut.Store("l3")
	time.Sleep(time.Second) // l3 raises its ballot far above l2's
	cut.Store("")
	time.Sleep(time.Second)
	leader("l1", "l2", "l3")
}
