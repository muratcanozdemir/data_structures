package distsql

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/sqldb"
)

const (
	maxStatement = 1 << 20
	idleSession  = time.Minute
)

// session is an open transaction held by its coordinator between requests. It
// is lost, uncommitted, if that node stops.
type session struct {
	mu   sync.Mutex
	txn  *Txn
	used time.Time
	done bool
}

// Handler serves clients and other nodes.
//
//	POST /sql                one statement in its own transaction
//	POST /tx                 begin; ?serializable=true
//	POST /tx/{id}            a statement in that transaction
//	POST /tx/{id}/commit
//	POST /tx/{id}/rollback
//	GET  /shards, /shards/{shard}
//	POST /shards/{shard}/split/{to}          hand half its keys to another
//	POST /shards/{shard}/move/{to}           hand over all of them
//	POST /shards/{shard}/{change}/{node}     add, promote or remove a replica
//
// A transaction lives on the node that began it: send the rest there.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /raft/{group}", s.host.ServeRaft)
	mux.HandleFunc("POST /shard/{group}", s.serveShard)
	mux.HandleFunc("GET /shards", s.showShards)
	mux.HandleFunc("GET /shards/{shard}", s.showShard)
	mux.HandleFunc("POST /shards/{shard}/split/{to}", s.startMove(true))
	mux.HandleFunc("POST /shards/{shard}/move/{to}", s.startMove(false))
	mux.HandleFunc("POST /shards/{shard}/{change}/{node}", s.changeReplicas)
	mux.HandleFunc("POST /sql", s.serveSQL)
	mux.HandleFunc("POST /tx", s.serveBegin)
	mux.HandleFunc("POST /tx/{id}", s.inSession(func(w http.ResponseWriter, r *http.Request, open *session) {
		statement, ok := readStatement(w, r)
		if !ok {
			return
		}
		result, err := sqldb.Execute(open.txn, statement)
		if err != nil { // part of the statement may have been applied
			open.done = true
			fail(w, err)
			return
		}
		json.NewEncoder(w).Encode(result)
	}))
	mux.HandleFunc("POST /tx/{id}/commit", s.inSession(func(w http.ResponseWriter, r *http.Request, open *session) {
		open.done = true
		if err := open.txn.Commit(); err != nil {
			fail(w, err)
		}
	}))
	mux.HandleFunc("POST /tx/{id}/rollback", s.inSession(func(w http.ResponseWriter, r *http.Request, open *session) {
		open.done = true
	}))
	return mux
}

// fail picks the status: 409 and 503 promise that nothing was committed.
func fail(w http.ResponseWriter, err error) {
	status := http.StatusBadRequest
	switch {
	case errors.Is(err, ErrUnknown):
		status = http.StatusGatewayTimeout
	case errors.Is(err, ErrConflict):
		status = http.StatusConflict
	case errors.Is(err, errUnreached), errors.Is(err, context.DeadlineExceeded):
		status = http.StatusServiceUnavailable
	}
	http.Error(w, err.Error(), status)
}

func readStatement(w http.ResponseWriter, r *http.Request) (string, bool) {
	var in struct {
		SQL string `json:"sql"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxStatement)).Decode(&in); err != nil || in.SQL == "" {
		http.Error(w, `need {"sql": "..."}`, http.StatusBadRequest)
		return "", false
	}
	return in.SQL, true
}

// deadline bounds one client request, however many shards it touches.
func deadline(r *http.Request) (context.Context, context.CancelFunc) {
	return context.WithTimeout(r.Context(), 2*requestTimeout)
}

func (s *Server) serveSQL(w http.ResponseWriter, r *http.Request) {
	statement, ok := readStatement(w, r)
	if !ok {
		return
	}
	ctx, cancel := deadline(r)
	defer cancel()
	txn, err := s.Begin(ctx, false)
	if err != nil {
		fail(w, errUnreached)
		return
	}
	result, err := sqldb.Execute(txn, statement)
	if err == nil {
		err = txn.Commit()
	}
	if err != nil {
		fail(w, err)
		return
	}
	json.NewEncoder(w).Encode(result)
}

func (s *Server) serveBegin(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := deadline(r)
	defer cancel()
	txn, err := s.Begin(ctx, r.URL.Query().Get("serializable") == "true")
	if err != nil {
		fail(w, errUnreached)
		return
	}
	s.mu.Lock()
	for id, old := range s.sessions { // sweep the abandoned ones
		if time.Since(old.used) > idleSession {
			delete(s.sessions, id)
		}
	}
	s.sessions[txn.start] = &session{txn: txn, used: time.Now()}
	s.mu.Unlock()
	json.NewEncoder(w).Encode(map[string]uint64{"id": txn.start})
}

func (s *Server) inSession(serve func(http.ResponseWriter, *http.Request, *session)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := txnID(r)
		s.mu.Lock()
		open := s.sessions[id]
		if open != nil {
			open.used = time.Now()
		}
		s.mu.Unlock()
		if open == nil {
			http.Error(w, "no such transaction on this node", http.StatusNotFound)
			return
		}
		if !open.mu.TryLock() {
			http.Error(w, "the transaction is busy", http.StatusTooManyRequests)
			return
		}
		defer open.mu.Unlock()
		if open.done {
			http.Error(w, "the transaction is over", http.StatusNotFound)
			return
		}
		ctx, cancel := deadline(r)
		defer cancel()
		open.txn.ctx = ctx
		serve(w, r, open)
		if open.done {
			s.mu.Lock()
			delete(s.sessions, id)
			s.mu.Unlock()
		}
	}
}
