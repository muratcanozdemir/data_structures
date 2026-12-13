// Package kv is a sharded, replicated key-value store served over HTTP. Keys
// are assigned to shards by consistent hashing, each shard is a Raft group, and
// each replica stores its data in an LSM tree. Which nodes hold a shard can be
// changed while it serves; the number of shards cannot.
//
// There is no authentication or TLS: run it only on a trusted network.
package kv

import (
	"bytes"
	"context"
	"encoding/gob"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/group"
	"github.com/muratcanozdemir/data_structures/capstone/raft"
	"github.com/muratcanozdemir/data_structures/capstone/ring"
)

const (
	maxValue     = 1 << 20
	virtualNodes = 100
	// requestTimeout bounds how long a client request waits for a commit.
	requestTimeout = 5 * time.Second
)

// Config is the same for every node.
type Config struct {
	// Nodes is every node that may ever hold a shard: node ID -> host:port.
	Nodes map[string]string `json:"nodes"`
	// Shards says which nodes each shard starts on: shard name -> node IDs.
	// Later changes are recorded in the shard's log, not here.
	Shards map[string][]string `json:"shards"`
}

// Options tune timing and testing. Zero values select the defaults.
type Options = group.Options

// Server is one node. It has a replica of every shard, which stays empty and
// silent unless the node is, or becomes, a member of that shard.
type Server struct {
	id     string
	config Config
	ring   ring.Ring
	host   *group.Host
	turn   atomic.Uint64 // which member to redirect to next
}

// Open recovers this node's state from dir and starts it.
func Open(id, dir string, config Config, options Options) (*Server, error) {
	host, err := group.New(id, config.Nodes, options)
	if err != nil {
		return nil, err
	}
	s := &Server{id: id, config: config, host: host,
		ring: ring.New(slices.Sorted(maps.Keys(config.Shards)), virtualNodes)}
	for shard, members := range config.Shards {
		machine, err := openMachine(options.Disk, filepath.Join(dir, shard, "data"))
		if err == nil {
			err = host.Add(shard, members, filepath.Join(dir, shard), machine)
		}
		if err != nil {
			host.Close()
			return nil, fmt.Errorf("shard %q: %w", shard, err)
		}
	}
	host.Start()
	return s, nil
}

// Close stops the node. Everything acknowledged is already on disk.
func (s *Server) Close() error { return s.host.Close() }

// Handler serves clients under /kv/, operators under /shards/ and other nodes
// under /raft/.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /kv/{key...}", s.serve(OpGet))
	mux.HandleFunc("PUT /kv/{key...}", s.serve(OpPut))
	mux.HandleFunc("DELETE /kv/{key...}", s.serve(OpDelete))
	mux.HandleFunc("GET /shards/{shard}", s.members)
	mux.HandleFunc("POST /shards/{shard}/{change}/{node}", s.change)
	mux.HandleFunc("POST /raft/{group}", s.host.ServeRaft)
	return mux
}

func (s *Server) serve(op int) http.HandlerFunc {
	return func(w http.ResponseWriter, request *http.Request) {
		c := Command{Op: op, Key: request.PathValue("key"), Client: request.Header.Get("X-Client-Id")}
		if c.Key == "" {
			http.Error(w, "empty key", http.StatusBadRequest)
			return
		}
		shard := s.ring.Shard(c.Key)
		if !s.host.Member(shard) { // another node's shard
			s.elsewhere(w, request, shard)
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
		var encoded bytes.Buffer
		if err := gob.NewEncoder(&encoded).Encode(c); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		applied, err := s.host.Execute(ctx, shard, encoded.Bytes())
		result, _ := applied.(Result)
		switch {
		case errors.Is(err, group.ErrNotLeader):
			s.toLeader(w, request, shard)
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

// elsewhere sends a request for a shard this node does not hold to one that
// did when it last heard. That node knows better, if the shard has moved on.
func (s *Server) elsewhere(w http.ResponseWriter, request *http.Request, shard string) {
	voters := slices.DeleteFunc(s.host.Members(shard).Voters, func(id string) bool { return id == s.id })
	if len(voters) == 0 {
		voters = s.config.Shards[shard]
	}
	// Taking turns, not chance, so that the correctness lab can replay a run.
	s.redirect(w, request, voters[s.turn.Add(1)%uint64(len(voters))])
}

func (s *Server) toLeader(w http.ResponseWriter, request *http.Request, shard string) {
	if leader := s.host.Leader(shard); leader != "" && leader != s.id {
		s.redirect(w, request, leader)
		return
	}
	w.Header().Set("Retry-After", "1")
	http.Error(w, "no leader yet", http.StatusServiceUnavailable)
}

// members reports a shard's membership as this node knows it.
func (s *Server) members(w http.ResponseWriter, request *http.Request) {
	shard := request.PathValue("shard")
	if _, ok := s.config.Shards[shard]; !ok {
		http.NotFound(w, request)
		return
	}
	m := s.host.Members(shard)
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{
		"voters": m.Voters, "learners": m.Learners, "leader": s.host.Leader(shard)})
}

var changes = map[string]raft.ChangeType{"add": raft.AddLearner, "promote": raft.Promote, "remove": raft.Remove}

// change adds a learner to a shard, promotes it, or removes a member.
func (s *Server) change(w http.ResponseWriter, request *http.Request) {
	shard, kind := request.PathValue("shard"), changes[request.PathValue("change")]
	if _, ok := s.config.Shards[shard]; !ok || kind == 0 {
		http.NotFound(w, request)
		return
	}
	if !s.host.Member(shard) {
		s.elsewhere(w, request, shard)
		return
	}
	ctx, cancel := context.WithTimeout(request.Context(), requestTimeout)
	defer cancel()
	err := s.host.Change(ctx, shard, raft.Change{Type: kind, ID: request.PathValue("node")})
	switch {
	case err == nil:
		w.WriteHeader(http.StatusNoContent)
	case errors.Is(err, group.ErrNotLeader):
		s.toLeader(w, request, shard)
	case errors.Is(err, raft.ErrBadChange):
		http.Error(w, err.Error(), http.StatusBadRequest)
	case errors.Is(err, raft.ErrChangePending), errors.Is(err, raft.ErrNotReady), errors.Is(err, raft.ErrCatchingUp):
		http.Error(w, err.Error(), http.StatusConflict) // try again
	default:
		http.Error(w, "outcome unknown: "+err.Error(), http.StatusGatewayTimeout)
	}
}

// redirect uses 307, which keeps the method and body.
func (s *Server) redirect(w http.ResponseWriter, request *http.Request, node string) {
	http.Redirect(w, request, "http://"+s.config.Nodes[node]+request.URL.RequestURI(),
		http.StatusTemporaryRedirect)
}
