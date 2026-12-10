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
)

func TestTable(t *testing.T) {
	locks, start := newTable(), time.Unix(1000, 0)
	run := func(slot uint64, op, owner string, token uint64, at time.Duration) Result {
		return locks.apply(slot, Command{Op: op, Name: "db", Owner: owner, Token: token,
			TTL: 10 * time.Second, Now: start.Add(at)})
	}
	alice := run(1, Acquire, "alice", 0, 0)
	if !alice.OK || run(2, Acquire, "bob", 0, time.Second).OK {
		t.Fatal("lock not exclusive")
	}
	bob := run(3, Acquire, "bob", 0, 11*time.Second)
	if !bob.OK || bob.Token <= alice.Token {
		t.Fatalf("expired lock: %+v", bob)
	}
	if run(4, Renew, "alice", alice.Token, 12*time.Second).OK {
		t.Fatal("lapsed holder renewed")
	}
	// A new leader with a slow clock cannot bring alice back to life.
	if run(5, Renew, "alice", alice.Token, 0).OK || !run(6, Release, "bob", bob.Token, 0).OK {
		t.Fatal("time went backwards")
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
	l, err := net.Listen("tcp", config.Nodes["l1"])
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
	locks, resource, written := newTable(), Fence{}, ""
	grant := func(slot uint64, owner string, at time.Duration) Result {
		return locks.apply(slot, Command{Op: Acquire, Name: "file", Owner: owner,
			TTL: time.Second, Now: time.Unix(0, 0).Add(at)})
	}
	alice := grant(1, "alice", 0)
	// alice pauses for longer than the lease and does not know it lapsed.
	bob := grant(2, "bob", time.Minute)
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
