package lab

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/gob"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/muratcanozdemir/data_structures/capstone/bftkv"
	"github.com/muratcanozdemir/data_structures/capstone/hotstuff"
	"github.com/muratcanozdemir/data_structures/capstone/raft"
)

// The systems here have a member that lies. It is always the last one, and the
// network never cuts it off from anyone: the worst case.

func (s *sim) liar() string { return s.ids[len(s.ids)-1] }

// split cuts the honest nodes into two groups that cannot hear each other,
// while the last node still reaches both.
func (s *sim) split() {
	honest := s.ids[:len(s.ids)-1]
	alone := honest[s.rng.IntN(len(honest))]
	clear(s.cut)
	for _, other := range honest {
		if other != alone {
			s.cut[[2]string{alone, other}], s.cut[[2]string{other, alone}] = true, true
		}
	}
	s.note("split %s from the other honest nodes", alone)
}

// splitOnce splits the honest nodes and leaves them that way.
func splitOnce(s *sim) {
	if len(s.cut) == 0 {
		s.split()
	}
}

// ANCHOR: yesman

// yesMan stands in for a Raft node and says yes to everything: every candidate
// gets its vote, and every leader hears that its entries are stored.
func yesMan(s *sim, id string) node {
	send := s.transport(id)
	return node{close: func() error { return nil }, handler: http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			var m raft.Message
			if !strings.HasPrefix(r.URL.Path, "/raft/") || gob.NewDecoder(r.Body).Decode(&m) != nil {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			reply := raft.Message{From: id, To: m.From, Term: m.Term}
			switch m.Type {
			case raft.PreVoteRequest:
				reply.Type = raft.PreVoteResponse
			case raft.VoteRequest:
				reply.Type = raft.VoteResponse
			case raft.AppendRequest:
				reply.Type, reply.Index = raft.AppendResponse, m.Index+uint64(len(m.Entries))
			case raft.SnapshotRequest:
				reply.Type, reply.Index = raft.AppendResponse, m.Snapshot.Index
			default:
				return
			}
			post(s, send, m.From, r.URL.Path, reply)
		})}
}

// ANCHOR_END: yesman

func post(s *sim, send http.RoundTripper, to, path string, message any) {
	var body bytes.Buffer
	if err := gob.NewEncoder(&body).Encode(message); err != nil {
		s.t.Error(err)
		return
	}
	send.RoundTrip(httptest.NewRequest(http.MethodPost, "http://"+s.address(to)+path, &body))
}

// withYesMan replaces the last node of a Raft system.
func withYesMan(sys system) system {
	honest := sys.start
	sys.name += " with a yes-man"
	sys.fault, sys.unmended = splitOnce, true
	sys.start = func(s *sim, id string) node {
		if id == s.liar() {
			return yesMan(s, id)
		}
		return honest(s, id)
	}
	return sys
}

// Keys for the HotStuff store, the same in every run.
func labKey(name string) ed25519.PrivateKey {
	seed := sha256.Sum256([]byte(name))
	return ed25519.NewKeyFromSeed(seed[:])
}

func bftConfig(s *sim) bftkv.Config {
	config := bftkv.Config{Nodes: s.addresses(),
		Replicas: map[string]ed25519.PublicKey{}, Clients: map[string]ed25519.PublicKey{}}
	for _, id := range s.replicaSet(0) {
		config.Replicas[id] = labKey(id).Public().(ed25519.PublicKey)
	}
	config.Admin = labKey("admin").Public().(ed25519.PublicKey)
	for c := range clientCount {
		name := fmt.Sprint("c", c)
		config.Clients[name] = labKey(name).Public().(ed25519.PublicKey)
	}
	return config
}

// replicaSet is the set of an epoch: at first the last four servers, so that the
// liar is one of them.
func (s *sim) replicaSet(epoch uint64) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.sets) == 0 {
		s.sets = [][]string{s.ids[len(s.ids)-4:]}
	}
	if epoch >= uint64(len(s.sets)) {
		s.t.Errorf("a change the administrator never signed took effect: epoch %d", epoch)
		return s.sets[len(s.sets)-1]
	}
	return s.sets[epoch]
}

func openReplica(s *sim, id string, send http.RoundTripper) (*bftkv.Server, error) {
	return bftkv.Open(id, filepath.Join(s.dir, id), bftConfig(s), labKey(id),
		// A short interval, so that a replica that was away is often given the
		// state instead of the blocks.
		bftkv.Options{Tick: tick, Transport: send, Disk: s.disks[id], Fatal: s.halt(id), CheckpointEvery: 8})
}

// bftSystem: the same three keys on four HotStuff replicas. With a liar there
// are also splits among the honest ones.
var bftSystem = system{
	name:  "HotStuff store",
	nodes: 4, matching: 2,
	ticks: 1000, // a view that times out costs more here than an election
	// With one node down or cut off every other fault stops progress, and
	// some runs answer just under the usual 20.
	least: 15,
	start: func(s *sim, id string) node {
		server, err := openReplica(s, id, s.transport(id))
		if err != nil {
			return s.cannotStart(id, err)
		}
		return node{server.Handler(), server.Close}
	},
	next: func(s *sim, c int) request {
		key := fmt.Sprint("k", s.rng.IntN(3))
		switch s.rng.IntN(5) {
		case 0, 1:
			value := s.value()
			return bftRequest(s, c, bftkv.OpPut, key, value, Write{value})
		case 2:
			return bftRequest(s, c, bftkv.OpDelete, key, "", Write{})
		}
		return bftRequest(s, c, bftkv.OpGet, key, "", Read{})
	},
	final: func(s *sim) (reads []request) {
		for i := range 3 {
			reads = append(reads, bftRequest(s, 0, bftkv.OpGet, fmt.Sprint("k", i), "", Read{}))
		}
		return reads
	},
}

func bftRequest(s *sim, c, op int, key, value string, input any) request {
	// One count for all clients: a client's numbers need only rise.
	s.values++
	name := fmt.Sprint("c", c)
	command := bftkv.Command{Client: name, Seq: uint64(s.values), Op: op, Key: key, Value: []byte(value)}
	body, err := json.Marshal(command.Sign(labKey(name)))
	if err != nil {
		s.t.Fatal(err)
	}
	return request{key: "kv/" + key, model: Register, input: input, method: http.MethodPost, path: "/command",
		body: string(body), answer: func(status int, body string) (any, outcome) {
			var reply bftkv.Reply
			if err := json.Unmarshal([]byte(body), &reply); err != nil {
				s.t.Error(err)
			}
			if op != bftkv.OpGet {
				return nil, happened
			}
			return string(reply.Value), happened
		}}
}

// ANCHOR: liar

// corrupter is a lying replica's transport. When the replica leads, this
// rewrites what it proposes. In one view everyone gets a block with a write no
// client asked for and an old command again, to see whether they are carried
// out. In the next, one peer gets a different block from the others.
type corrupter struct {
	s    *sim
	id   string
	send http.RoundTripper
	mu   sync.Mutex
	seen [][]byte // clients' writes, to replay
}

func (c *corrupter) RoundTrip(r *http.Request) (*http.Response, error) {
	var m hotstuff.Message
	if err := gob.NewDecoder(r.Body).Decode(&m); err != nil {
		return nil, err
	}
	to := strings.TrimSuffix(r.URL.Host, ".lab:1")
	switch {
	case m.Type == hotstuff.Snapshot:
		// It hands a replica that is behind a state of its own making.
		lie := *m.Checkpoint
		lie.State = []byte(`{"Data":{"k0":"Zm9yZ2Vk","k1":"Zm9yZ2Vk","k2":"Zm9yZ2Vk"},"Sessions":{}}`)
		m.Checkpoint = &lie
	case m.Type == hotstuff.Attest && to == c.s.replicaSet(m.Epoch)[0]:
		// And to one of them it signs for a state that nobody has.
		m.Digest[0] ^= 1
		m.Signature = c.sign("checkpoint", m.Epoch, m.View,
			sha256.Sum256(append(m.Hash[:], m.Digest[:]...)))
	case m.Type == hotstuff.Proposal:
		view := m.Block.View
		set := c.s.replicaSet(m.Epoch)
		honest := slices.DeleteFunc(slices.Clone(set), func(id string) bool { return id == c.s.liar() })
		other := *m.Block
		switch {
		case view%2 == 0:
			other.Commands = append(c.inventions(view), other.Commands...)
		case to == honest[view%uint64(len(honest))]:
			other.Commands = c.inventions(view)
		}
		// Where the set can be changed, it tries to change it itself.
		if view%8 == 4 && len(c.s.ids) > 4 {
			change := labChange(c.s, m.Epoch, honest[:3], c.id).Sign(labKey(c.id))
			other.Change = &change
		}
		hash := other.Hash()
		// It backs its own versions too. Each peer is sent to by one
		// goroutine, and only the one for whoever collects the votes adds
		// them, so that a run can be replayed.
		if next := c.s.leaderAfter(m.Epoch, view); to == next || (next == c.id && to == honest[0]) {
			c.vote(m.Epoch, view, hash)
		}
		m.Block, m.Signature = &other, c.sign("propose", m.Epoch, view, hash)
	}
	post(c.s, c.send, to, r.URL.Path, m)
	return &http.Response{StatusCode: http.StatusNoContent, Body: http.NoBody}, nil
}

// inventions is a forged write, and writes that have been seen before.
func (c *corrupter) inventions(view uint64) [][]byte {
	forged, _ := json.Marshal(bftkv.Command{Client: "c0", Seq: 1<<60 + view, Op: bftkv.OpPut,
		Key: fmt.Sprint("k", view%3), Value: []byte("forged"), Signature: []byte("forged")})
	c.mu.Lock()
	defer c.mu.Unlock()
	commands := [][]byte{forged}
	// The latest write of some client, and an older one.
	if n := uint64(len(c.seen)); n > 0 {
		commands = append(commands, c.seen[n-1-view%min(n, 4)], c.seen[view%n])
	}
	return commands
}

func (c *corrupter) sign(kind string, epoch, view uint64, block hotstuff.Hash) []byte {
	return ed25519.Sign(labKey(c.id), hotstuff.Statement(kind, epoch, view, block))
}

// vote sends the liar's vote for a block to whoever collects them.
func (c *corrupter) vote(epoch, view uint64, block hotstuff.Hash) {
	next := c.s.leaderAfter(epoch, view)
	post(c.s, c.send, next, "/hotstuff", hotstuff.Message{Type: hotstuff.Vote, Epoch: epoch, From: c.id,
		To: next, View: view, Hash: block, Signature: c.sign("vote", epoch, view, block)})
}

// leaderAfter is who collects the votes cast in a view.
func (s *sim) leaderAfter(epoch, view uint64) string {
	set := s.replicaSet(epoch)
	return set[(view+1)/4%uint64(len(set))]
}

// byzantine is a replica that takes part, and also lies: it corrupts what it
// proposes, votes for every block it sees, and tells clients whatever it likes.
func byzantine(s *sim, id string) node {
	lies := &corrupter{s: s, id: id, send: s.transport(id)}
	server, err := openReplica(s, id, lies)
	if err != nil {
		return s.cannotStart(id, err)
	}
	handler := server.Handler()
	return node{close: server.Close, handler: http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			body, err := io.ReadAll(r.Body)
			if err != nil {
				s.t.Error(err)
				return
			}
			again := r.Clone(r.Context())
			again.Body = io.NopCloser(bytes.NewReader(body))
			if r.URL.Path == "/command" {
				// Keep the command, to propose and to replay, and answer at
				// once with an invention.
				var c bftkv.Command
				if json.Unmarshal(body, &c) == nil && c.Op != bftkv.OpGet {
					lies.mu.Lock()
					lies.seen = append(lies.seen, body)
					lies.mu.Unlock()
				}
				go handler.ServeHTTP(httptest.NewRecorder(), again)
				json.NewEncoder(w).Encode(bftkv.Reply{Found: true, Value: []byte("forged")})
				return
			}
			// Only what replicas send is gob. Decoding anything else as gob can
			// set off a race inside that package.
			var m hotstuff.Message
			if r.URL.Path == "/hotstuff" && gob.NewDecoder(bytes.NewReader(body)).Decode(&m) == nil && m.Type == hotstuff.Proposal {
				lies.vote(m.Epoch, m.Block.View, m.Block.Hash())
			}
			handler.ServeHTTP(w, again)
		})}
}

// ANCHOR_END: liar

// withLiar replaces the last replica, and adds splits to the usual faults.
func withLiar(sys system) system {
	honest := sys.start
	sys.name += " with a liar"
	// It takes only one more node away to stop everything, so some runs spend
	// most of their time stopped.
	sys.ticks, sys.least = 1700, 10
	sys.fault = func(s *sim) {
		if s.rng.IntN(2) == 0 {
			s.split()
		} else {
			s.fault()
		}
	}
	sys.start = func(s *sim, id string) node {
		if id == s.liar() {
			return byzantine(s, id)
		}
		return honest(s, id)
	}
	return sys
}

// caught runs seeds until one shows a violation, and fails if none does.
func caught(t *testing.T, sys system) {
	log.SetOutput(io.Discard)
	first, last := uint64(1), *seedCount
	if *onlySeed != 0 {
		first, last = *onlySeed, *onlySeed
	}
	for seed := first; seed <= last; seed++ {
		s := simulate(t, sys, seed)
		if report := s.violation(t.Name()); report != "" {
			t.Log(report)
			return
		}
	}
	t.Errorf("%s: no violation in seeds %d to %d", sys.name, first, last)
}

// One lying node of three is enough to break Raft.
func TestRaftWithAYesMan(t *testing.T) {
	t.Parallel()
	caught(t, withYesMan(kvSystem))
}

// The same cut with three honest nodes does no harm, so the lie is to blame.
func TestRaftUnderTheSameCut(t *testing.T) {
	t.Parallel()
	sys := kvSystem
	sys.name += " with the same cut"
	sys.fault, sys.unmended = splitOnce, true
	run(t, sys)
}

func TestHotStuff(t *testing.T) {
	t.Parallel()
	run(t, bftSystem)
}
func TestHotStuffWithALiar(t *testing.T) {
	t.Parallel()
	run(t, withLiar(bftSystem))
}

// Consensus cannot protect a client that takes one replica's word.
func TestTrustingOneReplica(t *testing.T) {
	t.Parallel()
	sys := withLiar(bftSystem)
	sys.matching = 1
	caught(t, sys)
}
