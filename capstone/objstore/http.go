package objstore

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"

	"github.com/muratcanozdemir/data_structures/capstone/group"
)

// Handler serves clients under /objects/, and other nodes.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /raft/{group}", s.host.ServeRaft)
	mux.HandleFunc("POST /shard/gossip", s.serveGossip)
	mux.HandleFunc("POST /shard/put", func(w http.ResponseWriter, r *http.Request) {
		var in stored
		if !read(w, r, &in) || !in.valid() {
			http.Error(w, "bad shard", http.StatusBadRequest)
		} else if err := s.disk.write(in.shardID, in.Data); err != nil {
			http.Error(w, "storing failed", http.StatusInternalServerError)
		}
	})
	mux.HandleFunc("POST /shard/get", func(w http.ResponseWriter, r *http.Request) {
		var id shardID
		if !read(w, r, &id) || !id.valid() {
			http.Error(w, "bad shard", http.StatusBadRequest)
		} else if data, err := s.disk.read(id); err != nil {
			http.Error(w, "no such shard", http.StatusNotFound)
		} else {
			json.NewEncoder(w).Encode(stored{id, data})
		}
	})
	mux.HandleFunc("POST /shard/catalog", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), requestTimeout)
		defer cancel()
		out, err := s.list(ctx)
		if err != nil {
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
			return
		}
		json.NewEncoder(w).Encode(out)
	})
	mux.HandleFunc("PUT /objects/{key...}", s.onLeader(s.servePut))
	mux.HandleFunc("GET /objects/{key...}", s.onLeader(s.serveGet))
	mux.HandleFunc("DELETE /objects/{key...}", s.onLeader(s.serveDelete))
	mux.HandleFunc("GET /metadata", s.atLeader(s.serveMembers))
	mux.HandleFunc("POST /metadata/{change}/{node}", s.atLeader(s.serveChange))
	return mux
}

func read(w http.ResponseWriter, r *http.Request, into any) bool {
	return json.NewDecoder(http.MaxBytesReader(w, r.Body, maxCall)).Decode(into) == nil
}

// onLeader serves a request for an object at the leader, which coordinates them
// all.
func (s *Server) onLeader(serve func(context.Context, http.ResponseWriter, *http.Request, string)) http.HandlerFunc {
	leading := s.atLeader(func(w http.ResponseWriter, r *http.Request) {
		serve(r.Context(), w, r, r.PathValue("key"))
	})
	return func(w http.ResponseWriter, r *http.Request) {
		if name := r.PathValue("key"); name == "" || len(name) > maxName {
			http.Error(w, "bad object name", http.StatusBadRequest)
			return
		}
		leading(w, r)
	}
}

// maxHops is how often a client is sent on before being told to come back. The
// way to a leader is two or three hops, and more means that nodes with old ideas
// of who votes are sending it round among themselves.
const maxHops = 4

// atLeader serves a request if this node leads, and otherwise sends the client
// on towards the one that does.
func (s *Server) atLeader(serve http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		to := s.leader()
		// A node that is not one of those that vote does not hear from the
		// leader, but one of them will send the client on.
		if keepers := s.keepers(); to == "" && !slices.Contains(keepers, s.id) {
			to = s.forward(keepers)
		}
		hops, _ := strconv.Atoi(r.URL.Query().Get("hops")) // none: 0
		switch {
		case to == s.id:
			ctx, cancel := context.WithTimeout(r.Context(), requestTimeout)
			defer cancel()
			serve(w, r.WithContext(ctx))
		case to == "" || s.address(to) == "" || hops >= maxHops:
			w.Header().Set("Retry-After", "1")
			http.Error(w, "no leader yet", http.StatusServiceUnavailable)
		default: // 307 keeps the method and body
			next := *r.URL
			next.RawQuery = "hops=" + strconv.Itoa(hops+1)
			http.Redirect(w, r, "http://"+s.address(to)+next.RequestURI(), http.StatusTemporaryRedirect)
		}
	}
}

// fail tells the client what it can tell from the error: 503 promises that
// nothing changed, and 504 that it is not known.
func fail(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errNotFound):
		http.Error(w, err.Error(), http.StatusNotFound)
	case errors.Is(err, errNothingHappened), errors.Is(err, group.ErrNotLeader):
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
	default:
		http.Error(w, "outcome unknown: "+err.Error(), http.StatusGatewayTimeout)
	}
}

func (s *Server) servePut(ctx context.Context, w http.ResponseWriter, r *http.Request, name string) {
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxObject))
	if err != nil {
		http.Error(w, "object too large or unreadable", http.StatusRequestEntityTooLarge)
		return
	}
	if err := s.put(ctx, name, data); err != nil {
		fail(w, err)
		return
	}
	w.WriteHeader(http.StatusCreated)
}

func (s *Server) serveGet(ctx context.Context, w http.ResponseWriter, _ *http.Request, name string) {
	data, err := s.get(ctx, name)
	if err != nil {
		fail(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Write(data)
}

func (s *Server) serveDelete(ctx context.Context, w http.ResponseWriter, _ *http.Request, name string) {
	if _, err := s.execute(ctx, command{Op: opDelete, Name: name}); err != nil {
		fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
