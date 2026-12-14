// Package bftnode runs a HotStuff replica over HTTP: it keeps the clock,
// carries messages between replicas and hands committed blocks to a state
// machine.
package bftnode

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/gob"
	"io"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/hotstuff"
)

const maxMessage = 256 << 20

// Config describes one replica.
type Config struct {
	ID       string
	Nodes    map[string]string            // replica ID -> host:port
	Replicas map[string]ed25519.PublicKey // replica ID -> key, of the first set
	Admin    ed25519.PublicKey            // who may change the set; nil means no one
	Key      ed25519.PrivateKey
	Dir      string
	Tick     time.Duration // zero selects 100ms
	// Transport carries messages to other replicas; nil means real HTTP.
	Transport http.RoundTripper
	// Apply is given each committed block's commands, in order, with the node
	// locked. It is also given every earlier block again after a restart.
	Apply func(commands [][]byte)
}

type peer struct {
	address string
	queue   chan hotstuff.Message
}

// Node is one replica.
type Node struct {
	id      string
	client  *http.Client
	storage *hotstuff.FileStorage
	apply   func([][]byte)
	done    context.Context
	stop    context.CancelFunc
	workers sync.WaitGroup

	mu      sync.Mutex // also guards the state machine
	node    *hotstuff.Node
	peers   map[string]peer
	changes []hotstuff.Change // committed, oldest first
	closed  bool
}

// Open recovers the replica's state from its directory and starts it.
func Open(config Config) (*Node, error) {
	if config.Tick == 0 {
		config.Tick = 100 * time.Millisecond
	}
	storage, err := hotstuff.OpenFileStorage(config.Dir)
	if err != nil {
		return nil, err
	}
	node, err := hotstuff.New(hotstuff.Config{ID: config.ID, Replicas: config.Replicas,
		Admin: config.Admin, Key: config.Key, Storage: storage})
	if err != nil {
		storage.Close()
		return nil, err
	}
	n := &Node{id: config.ID, storage: storage, node: node, apply: config.Apply,
		client: &http.Client{Timeout: 10 * time.Second, Transport: config.Transport},
		peers:  map[string]peer{}}
	n.done, n.stop = context.WithCancel(context.Background())
	for id, address := range config.Nodes {
		n.dial(id, address)
	}
	n.Locked(func() {}) // replay what is already on disk
	n.workers.Go(func() {
		ticker := time.NewTicker(config.Tick)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				n.Locked(node.Tick)
			case <-n.done.Done():
				return
			}
		}
	})
	return n, nil
}

// dial starts delivering to a replica at address.
func (n *Node) dial(id, address string) {
	if id == n.id || address == "" || n.peers[id].address == address {
		return
	}
	queue := make(chan hotstuff.Message, 1024)
	n.peers[id] = peer{address, queue}
	n.workers.Go(func() { n.deliver(address, queue) })
}

// Close stops the replica.
func (n *Node) Close() error {
	n.mu.Lock()
	n.closed = true // nothing starts another worker from here on
	n.stop()
	n.mu.Unlock()
	n.workers.Wait()
	return n.storage.Close()
}

// Done is closed when the replica is stopping.
func (n *Node) Done() <-chan struct{} { return n.done.Done() }

// Locked runs act, which may read the state machine and submit commands, and
// then carries out what the replica asks for. Nothing runs once it is closed.
func (n *Node) Locked(act func()) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.closed {
		return
	}
	act()
	messages := n.node.Messages() // saves, before anything is applied or sent
	for _, block := range n.node.Committed() {
		n.apply(block.Commands)
		if c := block.Change; c != nil {
			n.changes = append(n.changes, *c)
			for id, m := range c.Members {
				n.dial(id, m.Address)
			}
		}
	}
	for _, m := range messages {
		select { // never block: consensus copes with lost messages
		case n.peers[m.To].queue <- m: // nil, so never, if there is no address
		default:
		}
	}
}

// Reconfigure queues a change to the replica set. Like Submit, it must be
// called from within Locked.
func (n *Node) Reconfigure(change hotstuff.Change) error { return n.node.Reconfigure(change) }

// Changes returns the changes committed so far, oldest first. It must be called
// from within Locked.
func (n *Node) Changes() []hotstuff.Change { return slices.Clone(n.changes) }

// Member reports whether this replica is in the current set. It must be called
// from within Locked.
func (n *Node) Member() bool { return n.node.Member() }

// Submit queues a command to be ordered. It must be called from within Locked.
func (n *Node) Submit(command []byte) { n.node.Submit(command) }

// ServeHTTP takes a message from another replica.
func (n *Node) ServeHTTP(w http.ResponseWriter, request *http.Request) {
	var m hotstuff.Message
	body := http.MaxBytesReader(w, request.Body, maxMessage)
	if err := gob.NewDecoder(body).Decode(&m); err != nil {
		http.Error(w, "bad message", http.StatusBadRequest)
		return
	}
	n.Locked(func() { n.node.Step(m) })
	w.WriteHeader(http.StatusNoContent)
}

func (n *Node) deliver(address string, queue <-chan hotstuff.Message) {
	for {
		select {
		case <-n.done.Done():
			return
		case m := <-queue:
			var body bytes.Buffer
			if err := gob.NewEncoder(&body).Encode(m); err != nil {
				continue
			}
			request, err := http.NewRequestWithContext(n.done, http.MethodPost, "http://"+address+"/hotstuff", &body)
			if err != nil {
				continue
			}
			if response, err := n.client.Do(request); err == nil {
				io.Copy(io.Discard, response.Body)
				response.Body.Close()
			}
		}
	}
}
