package bftkv

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/gob"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/hotstuff"
)

const (
	maxCommand     = 1 << 20
	maxMessage     = 256 << 20
	requestTimeout = 5 * time.Second
)

// Options tune timing and testing. Zero values select the defaults.
type Options struct {
	Tick time.Duration
	// Transport carries messages to other replicas; nil means real HTTP.
	Transport http.RoundTripper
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
	config  Config
	client  *http.Client
	queues  map[string]chan hotstuff.Message
	storage *hotstuff.FileStorage
	done    context.Context
	stop    context.CancelFunc
	workers sync.WaitGroup

	mu       sync.Mutex
	node     *hotstuff.Node
	data     map[string][]byte
	sessions map[string]session
	waiters  map[string][]waiter // by client
	closed   bool
}

// Open recovers the replica's state from dir and starts it.
func Open(id, dir string, config Config, key ed25519.PrivateKey, options Options) (*Server, error) {
	if options.Tick == 0 {
		options.Tick = 100 * time.Millisecond
	}
	storage, err := hotstuff.OpenFileStorage(dir)
	if err != nil {
		return nil, err
	}
	node, err := hotstuff.New(hotstuff.Config{ID: id, Replicas: config.Replicas, Key: key, Storage: storage})
	if err != nil {
		storage.Close()
		return nil, err
	}
	s := &Server{config: config, storage: storage, node: node,
		client: &http.Client{Timeout: 10 * time.Second, Transport: options.Transport},
		queues: map[string]chan hotstuff.Message{}, data: map[string][]byte{},
		sessions: map[string]session{}, waiters: map[string][]waiter{}}
	s.done, s.stop = context.WithCancel(context.Background())
	for peer, address := range config.Nodes {
		if peer != id {
			queue := make(chan hotstuff.Message, 1024)
			s.queues[peer] = queue
			s.workers.Go(func() { s.deliver(address, queue) })
		}
	}
	s.locked(func() {}) // replay what is already on disk
	s.workers.Go(func() {
		ticker := time.NewTicker(options.Tick)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				s.locked(node.Tick)
			case <-s.done.Done():
				return
			}
		}
	})
	return s, nil
}

// Close stops the replica.
func (s *Server) Close() error {
	s.stop()
	s.workers.Wait()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	return s.storage.Close()
}

// locked runs act on the node and then carries out what it asks for.
func (s *Server) locked(act func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	act()
	for _, m := range s.node.Messages() {
		select { // never block: consensus copes with lost messages
		case s.queues[m.To] <- m:
		default:
		}
	}
	for _, block := range s.node.Committed() {
		for _, data := range block.Commands {
			s.execute(data)
		}
	}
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

// Handler serves clients at /command and other replicas at /hotstuff.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /command", s.serveCommand)
	mux.HandleFunc("POST /hotstuff", s.serveMessage)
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
	case err != nil:
		http.Error(w, "outcome unknown: "+err.Error(), http.StatusGatewayTimeout)
	case reply == nil:
		http.Error(w, "a newer command from this client has run", http.StatusConflict)
	default:
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(reply)
	}
}

// run queues the command and waits until it has been executed here.
func (s *Server) run(ctx context.Context, c Command, data []byte) (*Reply, error) {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	done := make(chan *Reply, 1)
	s.locked(func() {
		// This replica may have executed it before the client's copy arrived.
		switch last := s.sessions[c.Client]; {
		case c.Seq == last.seq:
			done <- &last.reply
		case c.Seq < last.seq:
			done <- nil
		default:
			s.waiters[c.Client] = append(s.waiters[c.Client], waiter{c.Seq, done})
			s.node.Submit(data)
		}
	})
	select {
	case reply := <-done:
		return reply, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-s.done.Done():
		return nil, errors.New("shutting down")
	}
}

func (s *Server) serveMessage(w http.ResponseWriter, request *http.Request) {
	var m hotstuff.Message
	body := http.MaxBytesReader(w, request.Body, maxMessage)
	if err := gob.NewDecoder(body).Decode(&m); err != nil {
		http.Error(w, "bad message", http.StatusBadRequest)
		return
	}
	s.locked(func() { s.node.Step(m) })
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) deliver(address string, queue <-chan hotstuff.Message) {
	for {
		select {
		case <-s.done.Done():
			return
		case m := <-queue:
			var body bytes.Buffer
			if err := gob.NewEncoder(&body).Encode(m); err != nil {
				continue
			}
			request, err := http.NewRequestWithContext(s.done, http.MethodPost, "http://"+address+"/hotstuff", &body)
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
