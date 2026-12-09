package lockd

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"path/filepath"
	"strings"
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
	for id, l := range listeners {
		s, err := Open(id, filepath.Join(dir, id), config, Options{Tick: 20 * time.Millisecond})
		if err != nil {
			t.Fatal(err)
		}
		server := &http.Server{Handler: s.Handler()}
		go server.Serve(l)
		stop[id] = func() { server.Close(); s.Close() }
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
