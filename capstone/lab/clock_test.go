package lab

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/broker"
	"github.com/muratcanozdemir/data_structures/capstone/lockd"
)

// A node's clock here is monotonic: it says how long has passed, not what time
// it is. Its origin differs from node to node and from one start to the next,
// and it may run fast or slow, within these bounds.
const (
	slowest, fastest = 0.8, 1.25
	// lease is the time to live of locks and group memberships, and soonest how
	// few ticks of real time the fastest clock takes to count it.
	lease   = time.Second
	soonest = int(float64(lease/tick) / fastest)
)

type timer struct {
	read time.Duration // what it showed at mark
	mark time.Time
	rate float64
}

func (t timer) now() time.Duration {
	return t.read + time.Duration(float64(time.Since(t.mark))*t.rate)
}

func (s *sim) startClock(id string) {
	origin := time.Duration(s.lives[id]*7+slices.Index(s.ids, id)) * time.Hour
	s.mu.Lock()
	defer s.mu.Unlock()
	s.timers[id] = timer{origin, time.Now(), 1}
}

func (s *sim) setRate(id string, rate float64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.timers[id] = timer{s.timers[id].now(), time.Now(), rate}
}

func (s *sim) clock(id string) func() time.Duration {
	return func() time.Duration {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.timers[id].now()
	}
}

// stalled tells a node whether it is paused, so that its timers stand still.
func (s *sim) stalled(id string) func() bool {
	return func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.paused[id]
	}
}

// pause stops a node as a long collection or a suspended machine would: it
// does nothing, and what is sent to it waits.
func (s *sim) pause(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.paused[id] = true
}

func (s *sim) resume(id string) {
	s.mu.Lock()
	held := s.held[id]
	delete(s.held, id)
	delete(s.paused, id)
	s.mu.Unlock()
	for _, serve := range held {
		serve()
	}
}

// clockFault is fault with pauses and clocks that drift.
func (s *sim) clockFault() {
	id := s.ids[s.rng.IntN(len(s.ids))]
	switch s.rng.IntN(6) {
	case 0:
		// Not with a node down already, or little would get done.
		if len(s.paused) == 0 && !slices.ContainsFunc(s.ids, func(id string) bool { return s.nodes[id] == nil }) {
			s.note("pause %s", id)
			s.pause(id)
		}
	case 1:
		for _, id := range s.ids {
			if s.paused[id] {
				s.note("resume %s", id)
				s.resume(id)
			}
		}
	case 2:
		rate := slowest + s.rng.Float64()*(fastest-slowest)
		s.note("the clock of %s runs at %.2f", id, rate)
		s.setRate(id, rate)
	default:
		s.fault()
	}
}

func withBadClocks(sys system) system {
	sys.name += " with bad clocks"
	sys.clocks = true
	return sys
}

// leaseSystem: clients take short leases, renew them, give them back, or just
// walk away.
var leaseSystem = system{
	name:   "lock leases with bad clocks",
	clocks: true,
	rots:   true,
	start:  lockSystem.start,
	next: func(s *sim, c int) request {
		owner := fmt.Sprint("c", c)
		if token := s.clients[c].token; token != 0 {
			switch s.rng.IntN(5) {
			case 0, 1:
				return leaseRequest(s, c, Renew{Owner: owner, Token: token, Sent: s.now}, "renew", token)
			case 2:
				s.clients[c].token = 0
				return leaseRequest(s, c, Release{Owner: owner, Token: token}, "release", token)
			case 3:
				s.clients[c].token = 0 // and never gives it back
			}
		}
		return leaseRequest(s, c, Acquire{Owner: owner, Sent: s.now}, "acquire", 0)
	},
	final: func(s *sim) []request {
		return []request{leaseRequest(s, 0, Acquire{Owner: "observer", Sent: s.now}, "acquire", 0)}
	},
	// By the end the faults are mended and every lease is long over, so a lock
	// that is still held is held for ever.
	check: func(s *sim) string {
		ops := s.history["lock"]
		last := ops[len(ops)-1].Output.(Grant)
		if !last.OK {
			return fmt.Sprintf("the lock is stuck with %s", last.Holder)
		}
		return ""
	},
}

func leaseRequest(s *sim, c int, input any, op string, token uint64) request {
	owner := "observer"
	switch in := input.(type) {
	case Acquire:
		owner = in.Owner
	case Renew:
		owner = in.Owner
	case Release:
		owner = in.Owner
	}
	body := fmt.Sprintf(`{"op":%q,"owner":%q,"token":%d,"ttl_ms":%d}`, op, owner, token, lease.Milliseconds())
	return request{key: "lock", model: Leases(soonest), input: input, method: http.MethodPost, path: "/locks/l",
		body: body, answer: func(status int, reply string) (any, outcome) {
			var result lockd.Result
			if status != http.StatusOK && status != http.StatusConflict {
				return Grant{}, judge(status)
			}
			if err := json.Unmarshal([]byte(reply), &result); err != nil {
				s.t.Error(err)
			}
			if result.OK && op == "acquire" {
				s.clients[c].token = result.Token
			}
			return Grant{OK: result.OK, Holder: result.Holder, Token: result.Token, Got: s.now}, happened
		}}
}

// membership is one reply that told a consumer where it stands.
type membership struct {
	member     string
	sent, got  int // ticks
	generation uint64
	partitions []int
}

// anything accepts any reply: joins are judged by checkMemberships instead.
var anything = Model{Step: func(state string, _ Op) (string, bool) { return state, true }}

// groupSystem: two consumers of one group, which keep their places by joining
// again, and are dropped if they stop.
var groupSystem = func() system {
	replies := map[*sim][]membership{}
	var mu = make(chan struct{}, 1) // runs of different seeds share the map
	add := func(s *sim, m membership) {
		mu <- struct{}{}
		defer func() { <-mu }()
		replies[s] = append(replies[s], m)
	}
	consume := func(s *sim, c int) request {
		member := []string{"a", "b"}[c%2]
		sent := s.now
		return request{key: "join", model: anything, input: Read{}, method: http.MethodPost, path: "/groups/g/topics/t/join",
			body: fmt.Sprintf(`{"member":%q}`, member), answer: func(status int, body string) (any, outcome) {
				var a broker.Assignment
				if status == http.StatusOK {
					json.Unmarshal([]byte(body), &a)
					s.clients[c].token, s.clients[c].sequence = a.Generation, -1
					if len(a.Partitions) > 0 {
						s.clients[c].sequence = a.Partitions[0]
					}
					add(s, membership{member, sent, s.now, a.Generation, a.Partitions})
				}
				return a.Generation, judge(status, http.StatusOK)
			}}
	}
	commit := func(s *sim, c int) request {
		member, partition, generation := []string{"a", "b"}[c%2], s.clients[c].sequence, s.clients[c].token
		s.values++
		offset, sent := s.values, s.now
		r := commitRequest(offset)
		r.key = fmt.Sprint("offset/g", partition)
		r.body = fmt.Sprintf(`{"member":%q,"generation":%d,"partition":%d,"offset":%d}`,
			member, generation, partition, offset)
		r.answer = func(status int, _ string) (any, outcome) {
			if status == http.StatusOK { // it was still the owner
				add(s, membership{"", sent, s.now, generation, []int{partition}})
				add(s, membership{member, sent, -1, generation, []int{partition}})
			}
			if status == http.StatusConflict {
				return nil, didNotHappen
			}
			return nil, judge(status, http.StatusOK)
		}
		return r
	}
	offsets := func(partition int) request {
		r := offsetsRequest()
		r.key = fmt.Sprint("offset/g", partition)
		r.answer = func(status int, body string) (any, outcome) {
			offsets := map[int]uint64{}
			json.Unmarshal([]byte(body), &offsets)
			out := ""
			if offset, ok := offsets[partition]; ok {
				out = fmt.Sprint(offset)
			}
			return out, judge(status, http.StatusOK)
		}
		return r
	}
	return system{
		name:   "consumer group with bad clocks",
		clocks: true,
		rots:   true,
		start: func(s *sim, id string) node {
			config := broker.Config{Nodes: s.addresses(), Topics: map[string]int{"t": 2}}
			server, err := broker.Open(id, s.dir+"/"+id, config,
				broker.Options{Raft: raftOptions(s, id), Session: lease})
			if err != nil {
				return s.cannotStart(id, err)
			}
			return node{server.Handler(), server.Close}
		},
		next: func(s *sim, c int) request {
			switch n := s.rng.IntN(8); {
			case n == 0:
				return offsets(s.rng.IntN(2))
			case n < 4 && s.clients[c].token != 0 && s.clients[c].sequence >= 0:
				return commit(s, c)
			}
			return consume(s, c)
		},
		// Only one consumer is left at the end.
		final: func(s *sim) []request { return []request{consume(s, 0), offsets(0), offsets(1)} },
		check: func(s *sim) string {
			mu <- struct{}{}
			all := replies[s]
			delete(replies, s)
			<-mu
			return checkMemberships(all)
		},
	}
}()

// checkMemberships looks for two owners of one partition in one generation,
// for a member dropped before its session could have run out, and for one that
// was never dropped.
func checkMemberships(all []membership) string {
	owners := map[string]string{}
	var last membership
	drops := 0
	for _, m := range all {
		if m.member == "" {
			continue
		}
		for _, p := range m.partitions {
			key := fmt.Sprintf("generation %d, partition %d", m.generation, p)
			if other, ok := owners[key]; ok && other != m.member {
				return fmt.Sprintf("%s belonged to both %s and %s", key, other, m.member)
			}
			owners[key] = m.member
		}
		if m.got < 0 { // from a commit, which says nothing of who is there
			continue
		}
		last = m
		if len(m.partitions) < 2 {
			continue
		}
		drops++
		for _, other := range all {
			// other had joined before m asked, and recently enough that it
			// should still have been there.
			if other.member != "" && other.member != m.member && other.got >= 0 && other.got < m.sent &&
				m.got-other.sent < soonest {
				return fmt.Sprintf("%s was dropped %d ticks after it joined at tick %d", other.member,
					m.got-other.sent, other.sent)
			}
		}
	}
	if len(last.partitions) != 2 {
		return fmt.Sprintf("a consumer that stopped was never dropped: %s has %v", last.member, last.partitions)
	}
	if drops < 2 {
		return "no member was ever dropped, so this run checked little"
	}
	return ""
}

func TestKeyValueStoreBadClocks(t *testing.T) {
	t.Parallel()
	run(t, withBadClocks(kvSystem))
}

func TestLockLeases(t *testing.T) {
	t.Parallel()
	run(t, leaseSystem)
}

func TestConsumerGroup(t *testing.T) {
	t.Parallel()
	run(t, groupSystem)
}

func TestDistributedSQLBadClocks(t *testing.T) {
	t.Parallel()
	run(t, withBadClocks(sqlSystem))
}
