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
	"sync"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/hotstuff"
)

const maxMessage = 256 << 20

// Config describes one replica.
type Config struct {
	ID       string
	Nodes    map[string]string            // replica ID -> host:port
	Replicas map[string]ed25519.PublicKey // replica ID -> key
	Key      ed25519.PrivateKey
	Dir      string
	Tick     time.Duration // zero selects 100ms
	// Transport carries messages to other replicas; nil means real HTTP.
	Transport http.RoundTripper
	// Apply is given each committed block's commands, in order, with the node
	// locked. It is also given every earlier block again after a restart.
	Apply func(commands [][]byte)
}

// Node is one replica.
type Node struct {
	client  *http.Client
	queues  map[string]chan hotstuff.Message
	storage *hotstuff.FileStorage
	apply   func([][]byte)
	done    context.Context
	stop    context.CancelFunc
	workers sync.WaitGroup

	mu     sync.Mutex // also guards the state machine
	node   *hotstuff.Node
	closed bool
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
		Key: config.Key, Storage: storage})
	if err != nil {
		storage.Close()
		return nil, err
	}
	n := &Node{storage: storage, node: node, apply: config.Apply,
		client: &http.Client{Timeout: 10 * time.Second, Transport: config.Transport},
		queues: map[string]chan hotstuff.Message{}}
	n.done, n.stop = context.WithCancel(context.Background())
	for peer, address := range config.Nodes {
		if peer != config.ID {
			queue := make(chan hotstuff.Message, 1024)
			n.queues[peer] = queue
			n.workers.Go(func() { n.deliver(address, queue) })
		}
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

// Close stops the replica.
func (n *Node) Close() error {
	n.stop()
	n.workers.Wait()
	n.mu.Lock()
	defer n.mu.Unlock()
	n.closed = true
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
	for _, m := range n.node.Messages() {
		select { // never block: consensus copes with lost messages
		case n.queues[m.To] <- m:
		default:
		}
	}
	for _, block := range n.node.Committed() {
		n.apply(block.Commands)
	}
}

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
