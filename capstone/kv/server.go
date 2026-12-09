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
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/group"
	"github.com/muratcanozdemir/data_structures/capstone/ring"
)

const (
	maxValue     = 1 << 20
	virtualNodes = 100
	// requestTimeout bounds how long a client request waits for a commit.
	requestTimeout = 5 * time.Second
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

// Server is one node: it holds a replica of every shard that lists it.
type Server struct {
	id     string
	config Config
	ring   ring.Ring
	host   *group.Host
}

// Open recovers this node's state from dir and starts it.
func Open(id, dir string, config Config, options Options) (*Server, error) {
	host, err := group.New(id, config.Nodes, group.Options(options))
	if err != nil {
		return nil, err
	}
	s := &Server{id: id, config: config, host: host,
		ring: ring.New(slices.Sorted(maps.Keys(config.Shards)), virtualNodes)}
	for shard, members := range config.Shards {
		if !slices.Contains(members, id) {
			continue
		}
		machine, err := openMachine(filepath.Join(dir, shard, "data"))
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

// Handler serves clients under /kv/ and other nodes under /raft/.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /kv/{key...}", s.serve(OpGet))
	mux.HandleFunc("PUT /kv/{key...}", s.serve(OpPut))
	mux.HandleFunc("DELETE /kv/{key...}", s.serve(OpDelete))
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
		var encoded bytes.Buffer
		if err := gob.NewEncoder(&encoded).Encode(c); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		applied, err := s.host.Execute(ctx, shard, encoded.Bytes())
		result, _ := applied.(Result)
		switch {
		case errors.Is(err, group.ErrNotLeader):
			if leader := s.host.Leader(shard); leader != "" && leader != s.id {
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
