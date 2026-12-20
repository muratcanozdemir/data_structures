package distsql

import (
	"context"
	"encoding/json"
	"errors"
	"io"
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
//
// A statement to /sql, or a commit, may carry "client" and "seq", a name and a
// number that rises with each request. Sent again with the same number it is
// answered as before and not applied again. A client has one such request in
// flight at a time.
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
		in, ok := readStatement(w, r)
		if !ok {
			return
		}
		result, err := sqldb.Execute(open.txn, in.SQL)
		if err != nil { // part of the statement may have been applied
			open.done = true
			fail(w, err)
			return
		}
		json.NewEncoder(w).Encode(result)
	}, noSession))
	mux.HandleFunc("POST /tx/{id}/commit", s.serveCommit())
	mux.HandleFunc("POST /tx/{id}/rollback", s.inSession(func(w http.ResponseWriter, r *http.Request, open *session) {
		open.done = true
	}, noSession))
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
	case errors.Is(err, ErrStale):
		status = http.StatusGone
	case errors.Is(err, ErrReused):
		status = http.StatusUnprocessableEntity
	case errors.Is(err, errUnreached), errors.Is(err, context.DeadlineExceeded):
		status = http.StatusServiceUnavailable
	}
	http.Error(w, err.Error(), status)
}

// body is what a client sends.
type body struct {
	SQL    string `json:"sql"`
	Client string `json:"client"` // with Seq, numbers the request
	Seq    uint64 `json:"seq"`
}

// readBody reads a request. An empty one is allowed: a commit needs none.
func readBody(w http.ResponseWriter, r *http.Request) (body, bool) {
	var in body
	err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxStatement)).Decode(&in)
	switch {
	case err != nil && err != io.EOF:
		http.Error(w, "bad request body", http.StatusBadRequest)
	case (in.Client == "") != (in.Seq == 0) || len(in.Client) > maxClient:
		http.Error(w, "a numbered request needs a client name of at most 128 bytes and a seq above zero", http.StatusBadRequest)
	default:
		return in, true
	}
	return in, false
}

func readStatement(w http.ResponseWriter, r *http.Request) (body, bool) {
	in, ok := readBody(w, r)
	if ok && in.SQL == "" {
		http.Error(w, `need {"sql": "..."}`, http.StatusBadRequest)
		return in, false
	}
	return in, ok
}

// deadline bounds one client request, however many shards it touches.
func deadline(r *http.Request) (context.Context, context.CancelFunc) {
	return context.WithTimeout(r.Context(), 2*requestTimeout)
}

func (s *Server) serveSQL(w http.ResponseWriter, r *http.Request) {
	in, ok := readStatement(w, r)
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
	reply, err := run(txn, in)
	if err != nil {
		fail(w, err)
		return
	}
	w.Write(append(reply, '\n'))
}

// run executes one statement and commits it, unless it is a numbered request
// that has committed already.
func run(txn *Txn, in body) ([]byte, error) {
	if in.Client != "" {
		if reply, done, err := txn.Answered(in.Client, in.Seq, in.SQL); err != nil || done {
			return reply, err
		}
	}
	result, err := sqldb.Execute(txn, in.SQL)
	if err != nil {
		return nil, err
	}
	reply, err := json.Marshal(result)
	if err == nil && in.Client != "" {
		err = txn.Answer(in.Client, in.Seq, in.SQL, reply)
	}
	if err != nil {
		return nil, err
	}
	return reply, txn.Commit()
}

// committing stands for the statement of a numbered commit.
const committing = "commit"

// serveCommit commits an open transaction. A numbered commit that is sent again
// after the transaction is over succeeds if the number has committed.
func (s *Server) serveCommit() http.HandlerFunc {
	return s.inSession(func(w http.ResponseWriter, r *http.Request, open *session) {
		in, ok := readBody(w, r)
		if !ok {
			return
		}
		open.done = true
		if in.Client != "" {
			_, done, err := open.txn.Answered(in.Client, in.Seq, committing)
			if err == nil && !done {
				err = open.txn.Answer(in.Client, in.Seq, committing, nil)
			}
			if err != nil {
				fail(w, err)
				return
			}
			if done { // the transaction was run again: discard this one
				return
			}
		}
		if err := open.txn.Commit(); err != nil {
			fail(w, err)
		}
	}, func(w http.ResponseWriter, r *http.Request, why string) {
		in, ok := readBody(w, r)
		if !ok {
			return
		}
		if in.Client != "" {
			ctx, cancel := deadline(r)
			defer cancel()
			txn, err := s.Begin(ctx, false)
			if err != nil {
				fail(w, errUnreached)
				return
			}
			_, done, err := txn.Answered(in.Client, in.Seq, committing)
			if err != nil {
				fail(w, err)
				return
			}
			if done {
				return
			}
		}
		noSession(w, r, why)
	})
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

func noSession(w http.ResponseWriter, _ *http.Request, why string) {
	http.Error(w, why, http.StatusNotFound)
}

// inSession calls serve with the open transaction the path names, or gone if
// there is none.
func (s *Server) inSession(serve func(http.ResponseWriter, *http.Request, *session),
	gone func(http.ResponseWriter, *http.Request, string)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := txnID(r)
		s.mu.Lock()
		open := s.sessions[id]
		if open != nil {
			open.used = time.Now()
		}
		s.mu.Unlock()
		if open == nil {
			gone(w, r, "no such transaction on this node")
			return
		}
		if !open.mu.TryLock() {
			http.Error(w, "the transaction is busy", http.StatusTooManyRequests)
			return
		}
		defer open.mu.Unlock()
		if open.done {
			gone(w, r, "the transaction is over")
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
