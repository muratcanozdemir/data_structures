package lockd

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"maps"
	mathrand "math/rand/v2"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/disk"
	"github.com/muratcanozdemir/data_structures/capstone/gobs"
	"github.com/muratcanozdemir/data_structures/capstone/gossip"
	"github.com/muratcanozdemir/data_structures/capstone/outbox"
	"github.com/muratcanozdemir/data_structures/capstone/paxos"
	"github.com/muratcanozdemir/data_structures/capstone/telemetry"
)

const (
	maxTTL = time.Hour
	// leaderSilence is how many ticks without a word from the leader, which
	// speaks every other tick, before it no longer counts.
	leaderSilence = 10
	maxMessage    = 4 << 30 // a snapshot of the locks, which arrives in parts
	waitTimeout   = 3 * time.Second
)

var (
	errNotLeader = errors.New("not the leader")
	errUnknown   = errors.New("overtaken by a snapshot") // it may have been applied
)

// Config is the same for every node.
type Config struct {
	Nodes map[string]string `json:"nodes"` // ID -> host:port
}

// Options tune timing and testing. Zero values select the defaults.
type Options struct {
	Tick          time.Duration
	SnapshotEvery uint64                     // slots between log compactions
	Blocked       func(from, to string) bool // simulates a partition
	Transport     http.RoundTripper          // nil means real HTTP
	// Clock is a monotonic clock, for measuring how long has passed: what it
	// reads means nothing by itself. Nil means this process's.
	Clock func() time.Duration
	// Stalled, if set, is asked before each tick whether to miss it, which
	// simulates a paused process.
	Stalled func() bool
	Seed    uint64  // makes gossip repeatable; zero means random
	Disk    disk.FS // nil means the real disk
	// Fatal, if set, is called in place of a panic when the node cannot keep
	// its state: its disk has failed, or it cannot apply its log. The server
	// must then be closed.
	Fatal func(error)
}

type outcome struct {
	result Result
	err    error
}

type waiter struct {
	id   string
	done chan outcome
}

// Server is one member of the lock service.
type Server struct {
	id       string
	config   Config
	options  Options
	detector *gossip.Detector
	queues   map[string]chan envelope
	client   *http.Client
	parts    outbox.Assembler

	mu      sync.Mutex
	node    *paxos.Node
	table   *table
	pending map[uint64]waiter // by slot
	idle    int               // ticks since this node last had a leader
	failed  bool              // it could not apply its log, and so does nothing more

	stop    context.CancelFunc
	done    context.Context
	workers sync.WaitGroup
}

type envelope struct {
	From  string
	Paxos *paxos.Message
	Beats gossip.Heartbeats
}

// Open recovers the node from path and starts it.
func Open(id, path string, config Config, options Options) (*Server, error) {
	if _, ok := config.Nodes[id]; !ok {
		return nil, fmt.Errorf("node %q is not in the config", id)
	}
	if options.Tick == 0 {
		options.Tick = 100 * time.Millisecond
	}
	if options.SnapshotEvery == 0 {
		options.SnapshotEvery = 10_000
	}
	if options.Clock == nil {
		start := time.Now()
		options.Clock = func() time.Duration { return time.Since(start) } // monotonic
	}
	peers := slices.DeleteFunc(slices.Sorted(maps.Keys(config.Nodes)), func(n string) bool { return n == id })
	node, err := paxos.OpenOn(disk.Or(options.Disk), id, peers, path)
	if err != nil {
		return nil, err
	}
	node.Fatal = options.Fatal
	s := &Server{id: id, config: config, options: options, node: node, table: newTable(options.Clock),
		detector: gossip.New(id, peers, 10*options.Tick),
		queues:   map[string]chan envelope{}, pending: map[uint64]waiter{},
		client: &http.Client{Timeout: 2 * time.Second, Transport: telemetry.Transport(options.Transport)}}
	if options.Seed != 0 {
		hash := fnv.New64a()
		hash.Write([]byte(id))
		s.detector.Rand = mathrand.New(mathrand.NewPCG(options.Seed, hash.Sum64()))
	}
	s.done, s.stop = context.WithCancel(context.Background())
	s.drain() // replay what is already chosen
	for _, peer := range peers {
		queue := make(chan envelope, 1024)
		s.queues[peer] = queue
		url := "http://" + config.Nodes[peer] + "/paxos"
		s.workers.Go(func() {
			outbox.Deliver(s.done, s.client, queue, func(e envelope) (string, any) { return url, e }, nil)
		})
	}
	s.workers.Go(func() {
		ticker := time.NewTicker(options.Tick)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				if options.Stalled == nil || !options.Stalled() {
					s.tick()
				}
			case <-s.done.Done():
				return
			}
		}
	})
	return s, nil
}

// Close stops the node.
func (s *Server) Close() error {
	s.stop()
	s.workers.Wait()
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.node.Close()
}

// ANCHOR: tick

// tick drives Paxos, and uses the failure detector to choose who campaigns: the
// first node, in name order, that looks alive. A wrong guess costs time, never
// safety.
func (s *Server) tick() {
	to, beats := s.detector.Beat()
	if to != "" {
		s.post(to, envelope{From: s.id, Beats: beats})
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.node.Tick()
	// The detector cannot answer this: a node that stopped leading is still alive.
	if s.node.IsLeader() || (s.node.Leader() != "" && s.node.Silence() < leaderSilence) {
		s.idle = 0
	} else {
		s.idle++
	}
	if s.idle > 5 && s.preferred() {
		s.node.Campaign()
		s.idle = 0
	}
	s.drain()
}

// ANCHOR_END: tick

func (s *Server) preferred() bool {
	for _, id := range slices.Sorted(maps.Keys(s.config.Nodes)) {
		if id == s.id {
			return true
		}
		if s.detector.Alive(id) && !s.blocked(id) {
			return false
		}
	}
	return false
}

func (s *Server) blocked(other string) bool {
	return s.options.Blocked != nil && (s.options.Blocked(s.id, other) || s.options.Blocked(other, s.id))
}

// drain sends what Paxos wants sent and applies what it has chosen. The caller
// holds s.mu, or has the only reference.
func (s *Server) drain() {
	for _, m := range s.node.Messages() {
		s.post(m.To, envelope{From: s.id, Paxos: &m})
	}
	if s.failed {
		return
	}
	// As with promises, a node that cannot keep its state must stop.
	failed := func(err error) bool {
		switch {
		case err == nil:
			return false
		case s.options.Fatal == nil:
			panic(fmt.Sprintf("lockd %s: %v", s.id, err))
		}
		s.failed = true
		s.options.Fatal(err)
		return true
	}
	snapshot, entries := s.node.Chosen()
	if snapshot != nil {
		restored, err := restoreTable(snapshot.Data, s.options.Clock)
		if failed(err) {
			return
		}
		s.table = restored
		for slot, w := range s.pending {
			if slot <= snapshot.Slot {
				delete(s.pending, slot)
				w.done <- outcome{err: errUnknown}
			}
		}
	}
	for _, e := range entries {
		var c Command
		var result Result
		if len(e.Value) > 0 && gobs.Decode(e.Value, &c) == nil {
			result = s.table.apply(e.Slot, c)
		}
		if w, ok := s.pending[e.Slot]; ok {
			delete(s.pending, e.Slot)
			if w.id == c.ID {
				w.done <- outcome{result: result}
			} else { // another leader's value won this slot
				w.done <- outcome{err: errNotLeader}
			}
		}
	}
	if n := len(entries); n > 0 && entries[n-1].Slot >= s.node.SnapshotSlot()+s.options.SnapshotEvery {
		data, err := s.table.snapshot()
		if !failed(err) {
			failed(s.node.Compact(entries[n-1].Slot, data))
		}
	}
}

// execute agrees on a command and returns what applying it produced.
func (s *Server) execute(ctx context.Context, c Command) (_ Result, err error) {
	ctx, end := commands.Within(ctx)
	defer end(&err)
	c.ID = rand.Text()
	done := make(chan outcome, 1)
	s.mu.Lock()
	c.Lapsed = s.table.lapsed()
	buffer, err := gobs.Encode(c)
	if err != nil {
		s.mu.Unlock()
		return Result{}, err
	}
	slot, ok := s.node.Propose(buffer)
	if !ok {
		s.mu.Unlock()
		return Result{}, errNotLeader
	}
	s.pending[slot] = waiter{c.ID, done}
	s.drain()
	s.mu.Unlock()
	select {
	case o := <-done:
		return o.result, o.err
	case <-ctx.Done():
		return Result{}, ctx.Err()
	}
}

func (s *Server) post(to string, e envelope) {
	if s.blocked(to) {
		return
	}
	select {
	case s.queues[to] <- e:
	default: // Paxos repeats what matters
	}
}

// Handler serves POST /locks/{name} for clients and /paxos for peers. There is
// no authentication: any caller may claim to be any owner.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /locks/{name}", s.serve)
	mux.HandleFunc("POST /paxos", func(w http.ResponseWriter, r *http.Request) {
		var e envelope
		data, whole, err := s.parts.Read(w, r, maxMessage)
		if err == nil && !whole {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if err == nil {
			err = gobs.Decode(data, &e)
		}
		if err != nil {
			http.Error(w, "bad message", http.StatusBadRequest)
			return
		}
		if _, member := s.queues[e.From]; !member || s.blocked(e.From) {
			http.Error(w, "not reachable", http.StatusServiceUnavailable)
			return
		}
		s.detector.Merge(e.Beats)
		if e.Paxos != nil && e.Paxos.From == e.From && e.Paxos.To == s.id {
			s.mu.Lock()
			s.node.Step(*e.Paxos)
			s.drain()
			s.mu.Unlock()
		}
		w.WriteHeader(http.StatusNoContent)
	})
	return mux
}

type request struct {
	Op    string `json:"op"`
	Owner string `json:"owner"`
	Token uint64 `json:"token"`
	TTLms int64  `json:"ttl_ms"`
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	var in request
	err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&in)
	ttl := time.Duration(in.TTLms) * time.Millisecond
	valid := err == nil && in.Owner != "" &&
		(in.Op == Release || ((in.Op == Acquire || in.Op == Renew) && ttl > 0 && ttl <= maxTTL))
	if !valid {
		http.Error(w, `need {"op": "acquire|renew|release", "owner", "ttl_ms", "token"}`, http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), waitTimeout)
	defer cancel()
	result, err := s.execute(ctx, Command{Op: in.Op, Name: r.PathValue("name"), Owner: in.Owner,
		Token: in.Token, TTL: ttl})
	switch {
	case errors.Is(err, errNotLeader):
		s.mu.Lock()
		leader := s.node.Leader()
		s.mu.Unlock()
		if leader != "" && leader != s.id {
			http.Redirect(w, r, "http://"+s.config.Nodes[leader]+r.URL.RequestURI(), http.StatusTemporaryRedirect)
			return
		}
		http.Error(w, "no leader yet", http.StatusServiceUnavailable)
	case err != nil:
		http.Error(w, "outcome unknown: "+err.Error(), http.StatusGatewayTimeout)
	default:
		if !result.OK {
			w.WriteHeader(http.StatusConflict)
		}
		json.NewEncoder(w).Encode(result)
	}
}
