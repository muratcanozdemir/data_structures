package lab

import (
	"cmp"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/broker"
	"github.com/muratcanozdemir/data_structures/capstone/group"
	"github.com/muratcanozdemir/data_structures/capstone/kv"
	"github.com/muratcanozdemir/data_structures/capstone/lockd"
)

var (
	onlySeed   = flag.Uint64("seed", 0, "run only this seed")
	seedCount  = flag.Uint64("seeds", 4, "how many seeds to run")
	printTrace = flag.Bool("trace", false, "print every step of a failing run")
)

func raftOptions(s *sim, id string) group.Options {
	// A small SnapshotEvery makes recovery go through snapshots too.
	return group.Options{Tick: tick, SnapshotEvery: 16, Seed: s.seed + 1, Transport: s.transport(id),
		Disk: s.disks[id], Wake: s.waker(id), Clock: s.clock(id), Stalled: s.stalled(id), Fatal: s.halt(id)}
}

// kvSystem: reads, writes and deletes of three keys in one Raft group.
var kvSystem = system{
	name: "key-value store",
	rots: true,
	start: func(s *sim, id string) node {
		config := kv.Config{Nodes: s.addresses(), Shards: map[string][]string{"s": s.ids}}
		server, err := kv.Open(id, filepath.Join(s.dir, id), config, raftOptions(s, id))
		if err != nil {
			return s.cannotStart(id, err)
		}
		return node{server.Handler(), server.Close}
	},
	next: func(s *sim, c int) request {
		key := fmt.Sprint("k", s.rng.IntN(3))
		switch s.rng.IntN(5) {
		case 0, 1:
			return kvWrite(key, http.MethodPut, s.value())
		case 2:
			return kvWrite(key, http.MethodDelete, "")
		}
		return kvRead(key)
	},
	final: func(*sim) []request { return []request{kvRead("k0"), kvRead("k1"), kvRead("k2")} },
}

func kvWrite(key, method, value string) request {
	return request{key: "kv/" + key, model: Register, input: Write{value}, method: method, path: "/kv/" + key,
		body: value, answer: func(status int, _ string) (any, outcome) {
			return nil, judge(status, http.StatusNoContent)
		}}
}

func kvRead(key string) request {
	return request{key: "kv/" + key, model: Register, input: Read{}, method: http.MethodGet, path: "/kv/" + key,
		answer: func(status int, body string) (any, outcome) {
			if status == http.StatusNotFound {
				return "", happened
			}
			return body, judge(status, http.StatusOK)
		}}
}

// judge reads the servers' contract: 503 and 409 refusals mean nothing was
// done, and any other failure leaves it open. If a server breaks that promise,
// the history stops making sense and the check fails.
func judge(status int, success ...int) outcome {
	switch {
	case slices.Contains(success, status):
		return happened
	case status == http.StatusServiceUnavailable:
		return didNotHappen
	}
	return unknown
}

// lockSystem: clients competing for one Multi-Paxos lock.
var lockSystem = system{
	name: "lock service",
	rots: true,
	start: func(s *sim, id string) node {
		path := filepath.Join(s.dir, id)
		server, err := lockd.Open(id, path, lockd.Config{Nodes: s.addresses()},
			lockd.Options{Tick: tick, SnapshotEvery: 16, Seed: s.seed + 1, Transport: s.transport(id),
				Disk: s.disks[id], Clock: s.clock(id), Stalled: s.stalled(id), Fatal: s.halt(id)})
		if err != nil {
			return s.cannotStart(id, err)
		}
		return node{server.Handler(), server.Close}
	},
	next: func(s *sim, c int) request {
		owner := fmt.Sprint("c", c)
		if token := s.clients[c].token; token != 0 && s.rng.IntN(3) != 0 {
			s.clients[c].token = 0
			return lockRequest(s, c, Release{owner, token}, "release", token)
		}
		return lockRequest(s, c, Acquire{Owner: owner}, "acquire", 0)
	},
	final: func(s *sim) []request {
		return []request{lockRequest(s, 0, Acquire{Owner: "observer"}, "acquire", 0)}
	},
}

func lockRequest(s *sim, c int, input any, op string, token uint64) request {
	owner := "observer"
	switch in := input.(type) {
	case Acquire:
		owner = in.Owner
	case Release:
		owner = in.Owner
	}
	body := fmt.Sprintf(`{"op":%q,"owner":%q,"token":%d,"ttl_ms":3600000}`, op, owner, token)
	return request{key: "lock", model: Lock, input: input, method: http.MethodPost, path: "/locks/l", body: body,
		answer: func(status int, reply string) (any, outcome) {
			var result lockd.Result
			if status == http.StatusOK || status == http.StatusConflict {
				if err := json.Unmarshal([]byte(reply), &result); err != nil {
					s.t.Error(err)
				}
				if result.OK && op == "acquire" {
					s.clients[c].token = result.Token
				}
				// A refusal is an answer: the model checks who it names.
				return Grant{OK: result.OK, Holder: result.Holder, Token: result.Token}, happened
			}
			return Grant{}, judge(status)
		}}
}

// brokerSystem: one partition appended to and read, and one consumer group's
// offset committed and read.
var brokerSystem = system{
	name: "message broker",
	rots: true,
	start: func(s *sim, id string) node {
		config := broker.Config{Nodes: s.addresses(), Topics: map[string]int{"t": 1}}
		server, err := broker.Open(id, filepath.Join(s.dir, id), config,
			broker.Options{Raft: raftOptions(s, id), Session: time.Hour})
		if err != nil {
			return s.cannotStart(id, err)
		}
		return node{server.Handler(), server.Close}
	},
	next: func(s *sim, c int) request {
		switch s.rng.IntN(8) {
		case 0, 1, 2:
			return produceRequest(s.value())
		case 3, 4, 5:
			return fetchRequest()
		case 6:
			// One member, so its generation stays 1 once it has joined.
			if s.clients[c].sequence == 0 {
				return joinRequest(s, c)
			}
			s.values++
			return commitRequest(s.values)
		}
		return offsetsRequest()
	},
	final: func(*sim) []request { return []request{fetchRequest(), offsetsRequest()} },
}

func produceRequest(value string) request {
	return request{key: "log/t", model: Log, input: Append{value}, method: http.MethodPost,
		path: "/topics/t/messages", body: fmt.Sprintf(`{"value":%q}`, value),
		answer: func(status int, body string) (any, outcome) {
			var receipt broker.Receipt
			json.Unmarshal([]byte(body), &receipt)
			return int(receipt.Offset), judge(status, http.StatusOK)
		}}
}

func fetchRequest() request {
	return request{key: "log/t", model: Log, input: ReadLog{}, method: http.MethodGet,
		path: "/topics/t/partitions/0?offset=0",
		answer: func(status int, body string) (any, outcome) {
			var messages []broker.Message
			json.Unmarshal([]byte(body), &messages)
			values := make([]string, len(messages))
			for i, m := range messages {
				values[i] = m.Value
			}
			return strings.Join(values, ","), judge(status, http.StatusOK)
		}}
}

// joinRequest has no effect the model tracks; it is never recorded.
func joinRequest(s *sim, c int) request {
	return request{key: "join", input: Read{}, method: http.MethodPost, path: "/groups/g/topics/t/join",
		body: `{"member":"w"}`, answer: func(status int, _ string) (any, outcome) {
			if status == http.StatusOK {
				s.clients[c].sequence = 1
			}
			return nil, didNotHappen
		}}
}

func commitRequest(offset int) request {
	return request{key: "offset/g", model: Register, input: Write{fmt.Sprint(offset)}, method: http.MethodPost,
		path: "/groups/g/topics/t/commit",
		body: fmt.Sprintf(`{"member":"w","generation":1,"partition":0,"offset":%d}`, offset),
		answer: func(status int, _ string) (any, outcome) {
			if status == http.StatusConflict {
				return nil, didNotHappen
			}
			return nil, judge(status, http.StatusOK)
		}}
}

func offsetsRequest() request {
	return request{key: "offset/g", model: Register, input: Read{}, method: http.MethodGet,
		path: "/groups/g/topics/t/offsets",
		answer: func(status int, body string) (any, outcome) {
			offsets := map[int]uint64{}
			json.Unmarshal([]byte(body), &offsets)
			out := ""
			if offset, ok := offsets[0]; ok {
				out = fmt.Sprint(offset)
			}
			return out, judge(status, http.StatusOK)
		}}
}

func run(t *testing.T, sys system) {
	log.SetOutput(io.Discard)
	first, last := uint64(1), *seedCount
	if *onlySeed != 0 {
		first, last = *onlySeed, *onlySeed
	}
	for seed := first; seed <= last && !t.Failed(); seed++ {
		s := simulate(t, sys, seed)
		known, lost := s.operations()
		t.Logf("seed %d: %d answered, %d with unknown outcome", seed, known, lost)
		if known < cmp.Or(sys.least, 20) {
			t.Errorf("seed %d answered only %d operations: too few to mean much", seed, known)
		}
		s.verify(t)
	}
}

func TestKeyValueStore(t *testing.T) {
	t.Parallel()
	run(t, kvSystem)
}
func TestLockService(t *testing.T) {
	t.Parallel()
	run(t, lockSystem)
}
func TestBroker(t *testing.T) {
	t.Parallel()
	run(t, brokerSystem)
}

func TestSameSeedSameRun(t *testing.T) {
	t.Parallel()
	for _, sys := range []system{kvSystem, membershipSystem, lockSystem, brokerSystem, sqlSystem,
		bftSystem, withLiar(bftSystem), withYesMan(kvSystem), objectSystem(),
		withBadClocks(kvSystem), leaseSystem, groupSystem, withBadClocks(sqlSystem), splitSystem,
		leaderlessSystem(), gatewaySystem(), healthyGatewaySystem(),
		editorSystem(), streamSystem()} {
		t.Run(sys.name, func(t *testing.T) {
			t.Parallel()
			seed := cmp.Or(*onlySeed, 7)
			a, b := simulate(t, sys, seed), simulate(t, sys, seed)
			for i := range max(len(a.trace), len(b.trace)) {
				if i >= len(a.trace) || i >= len(b.trace) || a.trace[i] != b.trace[i] {
					t.Fatalf("%s: runs differ at step %d of %d and %d:\n%s\n%s", sys.name, i, len(a.trace), len(b.trace),
						strings.Join(a.trace[max(0, i-3):min(i+3, len(a.trace))], "\n"),
						strings.Join(b.trace[max(0, i-3):min(i+3, len(b.trace))], "\n"))
				}
			}
		})
	}
}
