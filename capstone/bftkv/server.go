package bftkv

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/bftnode"
	"github.com/muratcanozdemir/data_structures/capstone/disk"
	"github.com/muratcanozdemir/data_structures/capstone/hotstuff"
)

const (
	maxCommand     = 1 << 20
	requestTimeout = 5 * time.Second
)

// Options tune timing and testing. Zero values select the defaults.
type Options struct {
	Tick time.Duration
	// Transport carries messages to other replicas; nil means real HTTP.
	Transport http.RoundTripper
	// CheckpointEvery is how many views pass between checkpoints, after which
	// older blocks are discarded; zero selects 128.
	CheckpointEvery uint64
	Disk            disk.FS     // where state is kept; nil means the real disk
	Fatal           func(error) // see bftnode.Config
}

// session is what is remembered of a client: its last command and the reply.
type session struct {
	seq   uint64
	reply Reply
}

type waiter struct {
	seq  uint64
	done chan *Reply // nil if the command was overtaken by a newer one
}

// Server is one replica. Its data is held in memory and rebuilt after a restart
// by replaying every committed block.
type Server struct {
	config Config
	node   *bftnode.Node

	// Guarded by the node's lock.
	data     map[string][]byte
	sessions map[string]session
	waiters  map[string][]waiter // by client
}

// Open recovers the replica's state from dir and starts it.
func Open(id, dir string, config Config, key ed25519.PrivateKey, options Options) (*Server, error) {
	if options.CheckpointEvery == 0 {
		options.CheckpointEvery = 128
	}
	s := &Server{config: config, data: map[string][]byte{},
		sessions: map[string]session{}, waiters: map[string][]waiter{}}
	node, err := bftnode.Open(bftnode.Config{ID: id, Nodes: config.Nodes, Replicas: config.Replicas,
		Admin: config.Admin, Key: key, Dir: dir, Tick: options.Tick, Transport: options.Transport,
		Disk: options.Disk, Fatal: options.Fatal,
		CheckpointEvery: options.CheckpointEvery, Snapshot: s.snapshot, Restore: s.restore,
		Apply: func(commands [][]byte) {
			for _, data := range commands {
				s.execute(data)
			}
		}})
	if err != nil {
		return nil, err
	}
	s.node = node
	return s, nil
}

// Close stops the replica.
func (s *Server) Close() error { return s.node.Close() }

// state is what execute builds, as it goes into a checkpoint.
type state struct {
	Data     map[string][]byte
	Sessions map[string]savedSession
}

type savedSession struct {
	Seq   uint64
	Reply Reply
}

// snapshot writes the state the same way on every replica: JSON puts the keys
// of a map in order.
func (s *Server) snapshot() []byte {
	out := state{Data: s.data, Sessions: map[string]savedSession{}}
	for client, last := range s.sessions {
		out.Sessions[client] = savedSession{last.seq, last.reply}
	}
	data, err := json.Marshal(out)
	if err != nil {
		panic(err) // nothing in it can fail to encode
	}
	return data
}

func (s *Server) restore(data []byte) error {
	var in state
	if err := json.Unmarshal(data, &in); err != nil {
		return err
	}
	s.data, s.sessions = in.Data, map[string]session{}
	if s.data == nil {
		s.data = map[string][]byte{}
	}
	for client, last := range in.Sessions {
		s.sessions[client] = session{last.Seq, last.Reply}
		// Its commands up to here ran in blocks this replica never saw.
		s.answer(Command{Client: client, Seq: last.Seq}, last.Reply)
	}
	return nil
}

// ANCHOR: execute

// execute applies one committed command. Every honest replica must decide the
// same way, so the decision rests only on the command and what came before. A
// leader may have made the command up, or put an old one in again.
func (s *Server) execute(data []byte) {
	var c Command
	if json.Unmarshal(data, &c) != nil || !s.config.authentic(c) || c.Seq <= s.sessions[c.Client].seq {
		return
	}
	var reply Reply
	switch c.Op {
	case OpGet:
		reply.Value, reply.Found = s.data[c.Key]
	case OpPut:
		s.data[c.Key] = c.Value
	case OpDelete:
		delete(s.data, c.Key)
	}
	s.sessions[c.Client] = session{c.Seq, reply}
	s.answer(c, reply)
}

// ANCHOR_END: execute

// answer releases the requests waiting on this client's commands up to c.
func (s *Server) answer(c Command, reply Reply) {
	var later []waiter
	for _, w := range s.waiters[c.Client] {
		switch {
		case w.seq > c.Seq:
			later = append(later, w)
		case w.seq == c.Seq:
			w.done <- &reply
		default:
			w.done <- nil
		}
	}
	s.waiters[c.Client] = later
}

// Handler serves clients at /command, the administrator at /reconfigure,
// anyone at /changes and other replicas at /hotstuff.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /command", s.serveCommand)
	mux.Handle("POST /hotstuff", s.node)
	mux.HandleFunc("POST /reconfigure", s.serveReconfigure)
	mux.HandleFunc("GET /changes", func(w http.ResponseWriter, _ *http.Request) {
		var changes []hotstuff.Change
		s.node.Locked(func() { changes = s.node.Changes() })
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(changes)
	})
	return mux
}

func (s *Server) serveCommand(w http.ResponseWriter, request *http.Request) {
	data, err := io.ReadAll(http.MaxBytesReader(w, request.Body, maxCommand))
	var c Command
	if err == nil {
		err = json.Unmarshal(data, &c)
	}
	if err != nil {
		http.Error(w, "bad command", http.StatusBadRequest)
		return
	}
	if !s.config.authentic(c) {
		http.Error(w, "not signed by a known client", http.StatusForbidden)
		return
	}
	reply, err := s.run(request.Context(), c, data)
	switch {
	case errors.Is(err, errNotMember):
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
	case err != nil:
		http.Error(w, "outcome unknown: "+err.Error(), http.StatusGatewayTimeout)
	case reply == nil:
		http.Error(w, "a newer command from this client has run", http.StatusConflict)
	default:
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(reply)
	}
}

// serveReconfigure queues a change. It takes effect once committed, which
// /changes shows.
func (s *Server) serveReconfigure(w http.ResponseWriter, request *http.Request) {
	var change hotstuff.Change
	if err := json.NewDecoder(http.MaxBytesReader(w, request.Body, maxCommand)).Decode(&change); err != nil {
		http.Error(w, "bad change", http.StatusBadRequest)
		return
	}
	var err error
	s.node.Locked(func() { err = s.node.Reconfigure(change) })
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

var errNotMember = errors.New("this replica is not in the current set")

// run queues the command and waits until it has been executed here.
func (s *Server) run(ctx context.Context, c Command, data []byte) (_ *Reply, err error) {
	ctx, end := commands.Within(ctx)
	defer end(&err)
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	done := make(chan *Reply, 1)
	s.node.Locked(func() {
		// This replica may have executed it before the client's copy arrived.
		switch last := s.sessions[c.Client]; {
		case c.Seq == last.seq:
			done <- &last.reply
		case c.Seq < last.seq:
			done <- nil
		case !s.node.Member(): // it would never hear of the command again
			done <- nil
			err = errNotMember
		default:
			s.waiters[c.Client] = append(s.waiters[c.Client], waiter{c.Seq, done})
			s.node.Submit(data)
		}
	})
	if err != nil {
		return nil, err
	}
	select {
	case reply := <-done:
		return reply, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-s.node.Done():
		return nil, errors.New("shutting down")
	}
}
