// Package kv is a sharded, replicated key-value store served over HTTP. Keys
// are assigned to shards by consistent hashing, each shard is a Raft group, and
// each replica stores its data in an LSM tree.
//
// There is no authentication or TLS: run it only on a trusted network.
package kv

import (
	"bytes"
	"context"
	"encoding/gob"
	"errors"
	"fmt"
	"io"
	"maps"
	"math/rand/v2"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/raft"
	"github.com/muratcanozdemir/data_structures/capstone/ring"
)

const (
	maxValue       = 1 << 20
	maxRaftMessage = 256 << 20 // snapshots travel in one message
	virtualNodes   = 100
)

// Config is the same for every node. Membership is fixed.
type Config struct {
	Nodes  map[string]string   `json:"nodes"`  // node ID -> host:port
	Shards map[string][]string `json:"shards"` // shard name -> member node IDs
}

// Options tune timing and compaction. Zero values select the defaults.
type Options struct {
	Tick          time.Duration
	SnapshotEvery uint64 // entries between snapshots
	// Blocked simulates a partition: no Raft message passes between the two.
	Blocked func(from, to string) bool
}

type envelope struct {
	shard   string
	message raft.Message
}

// Server is one node: it holds a replica of every shard that lists it.
type Server struct {
	id       string
	config   Config
	ring     ring.Ring
	replicas map[string]*replica
	queues   map[string]chan envelope
	blocked  func(from, to string) bool
	client   *http.Client
	stop     context.CancelFunc
	done     context.Context
	workers  sync.WaitGroup
}

// Open recovers this node's state from dir and starts it.
func Open(id, dir string, config Config, options Options) (*Server, error) {
	if options.Tick == 0 {
		options.Tick = 100 * time.Millisecond
	}
	if options.SnapshotEvery == 0 {
		options.SnapshotEvery = 10_000
	}
	if _, ok := config.Nodes[id]; !ok {
		return nil, fmt.Errorf("node %q is not in the config", id)
	}
	for shard, members := range config.Shards {
		for _, member := range members {
			if _, ok := config.Nodes[member]; !ok {
				return nil, fmt.Errorf("shard %q lists unknown node %q", shard, member)
			}
		}
	}
	s := &Server{
		id: id, config: config,
		ring:     ring.New(slices.Sorted(maps.Keys(config.Shards)), virtualNodes),
		replicas: map[string]*replica{},
		queues:   map[string]chan envelope{},
		client:   &http.Client{Timeout: 10 * time.Second},
		blocked:  options.Blocked,
	}
	s.done, s.stop = context.WithCancel(context.Background())
	for peer := range config.Nodes {
		if peer != id {
			queue := make(chan envelope, 1024)
			s.queues[peer] = queue
			s.workers.Go(func() { s.deliver(config.Nodes[peer], queue) })
		}
	}
	for shard, members := range config.Shards {
		if !slices.Contains(members, id) {
			continue
		}
		peers := slices.DeleteFunc(slices.Clone(members), func(m string) bool { return m == id })
		r, err := openReplica(filepath.Join(dir, shard), raft.Config{ID: id, Peers: peers},
			s.sender(shard), options.SnapshotEvery)
		if err != nil {
			s.Close()
			return nil, fmt.Errorf("shard %q: %w", shard, err)
		}
		s.replicas[shard] = r
	}
	for _, r := range s.replicas {
		s.workers.Go(func() {
			ticker := time.NewTicker(options.Tick)
			defer ticker.Stop()
			for {
				select {
				case <-ticker.C:
					r.tick()
				case <-s.done.Done():
					return
				}
			}
		})
	}
	return s, nil
}

// Close stops the node. Everything acknowledged is already on disk.
func (s *Server) Close() error {
	s.stop()
	s.workers.Wait()
	var errs []error
	for _, r := range s.replicas {
		errs = append(errs, r.close())
	}
	return errors.Join(errs...)
}

// sender never blocks: Raft copes with lost messages by sending again.
func (s *Server) sender(shard string) func(raft.Message) {
	return func(m raft.Message) {
		if s.blocked != nil && (s.blocked(s.id, m.To) || s.blocked(m.To, s.id)) {
			return
		}
		select {
		case s.queues[m.To] <- envelope{shard, m}:
		default:
		}
	}
}

func (s *Server) deliver(address string, queue <-chan envelope) {
	for {
		select {
		case <-s.done.Done():
			return
		case e := <-queue:
			var body bytes.Buffer
			if err := gob.NewEncoder(&body).Encode(e.message); err != nil {
				continue
			}
			request, err := http.NewRequestWithContext(s.done, http.MethodPost,
				"http://"+address+"/raft/"+e.shard, &body)
			if err != nil {
				continue
			}
			if response, err := s.client.Do(request); err == nil {
				io.Copy(io.Discard, response.Body)
				response.Body.Close()
			}
		}
	}
}

// Handler serves clients under /kv/ and other nodes under /raft/.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /kv/{key...}", s.serve(OpGet))
	mux.HandleFunc("PUT /kv/{key...}", s.serve(OpPut))
	mux.HandleFunc("DELETE /kv/{key...}", s.serve(OpDelete))
	mux.HandleFunc("POST /raft/{shard}", s.receive)
	return mux
}

func (s *Server) receive(w http.ResponseWriter, request *http.Request) {
	shard := request.PathValue("shard")
	var m raft.Message
	body := http.MaxBytesReader(w, request.Body, maxRaftMessage)
	if err := gob.NewDecoder(body).Decode(&m); err != nil {
		http.Error(w, "bad message", http.StatusBadRequest)
		return
	}
	r, ok := s.replicas[shard]
	if !ok || m.To != s.id || m.From == s.id || !slices.Contains(s.config.Shards[shard], m.From) {
		http.Error(w, "not a member", http.StatusBadRequest)
		return
	}
	r.step(m)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) serve(op int) http.HandlerFunc {
	return func(w http.ResponseWriter, request *http.Request) {
		c := Command{Op: op, Key: request.PathValue("key"), Client: request.Header.Get("X-Client-Id")}
		if c.Key == "" {
			http.Error(w, "empty key", http.StatusBadRequest)
			return
		}
		shard := s.ring.Shard(c.Key)
		r, ok := s.replicas[shard]
		if !ok { // another node's shard
			members := s.config.Shards[shard]
			s.redirect(w, request, members[rand.IntN(len(members))])
			return
		}
		if c.Client != "" && op != OpGet {
			seq, err := strconv.ParseUint(request.Header.Get("X-Seq"), 10, 64)
			if err != nil {
				http.Error(w, "X-Client-Id needs a numeric X-Seq", http.StatusBadRequest)
				return
			}
			c.Seq = seq
		}
		if op == OpPut {
			value, err := io.ReadAll(http.MaxBytesReader(w, request.Body, maxValue))
			if err != nil {
				http.Error(w, "value too large or unreadable", http.StatusRequestEntityTooLarge)
				return
			}
			c.Value = value
		}
		ctx, cancel := context.WithTimeout(request.Context(), requestTimeout)
		defer cancel()
		result, err := r.execute(ctx, c)
		switch {
		case errors.Is(err, ErrNotLeader):
			if leader := r.leader(); leader != "" && leader != s.id {
				s.redirect(w, request, leader)
				return
			}
			w.Header().Set("Retry-After", "1")
			http.Error(w, "no leader yet", http.StatusServiceUnavailable)
		case err != nil:
			http.Error(w, "outcome unknown: "+err.Error(), http.StatusGatewayTimeout)
		case op != OpGet:
			w.WriteHeader(http.StatusNoContent)
		case !result.Found:
			http.NotFound(w, request)
		default:
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Write(result.Value)
		}
	}
}

// redirect uses 307, which keeps the method and body.
func (s *Server) redirect(w http.ResponseWriter, request *http.Request, node string) {
	http.Redirect(w, request, "http://"+s.config.Nodes[node]+request.URL.RequestURI(),
		http.StatusTemporaryRedirect)
}
