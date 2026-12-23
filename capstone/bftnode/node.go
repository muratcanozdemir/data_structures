// Package bftnode runs a HotStuff replica over HTTP: it keeps the clock,
// carries messages between replicas and hands committed blocks to a state
// machine.
package bftnode

import (
	"context"
	"crypto/ed25519"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/disk"
	"github.com/muratcanozdemir/data_structures/capstone/gobs"
	"github.com/muratcanozdemir/data_structures/capstone/hotstuff"
	"github.com/muratcanozdemir/data_structures/capstone/outbox"
	"github.com/muratcanozdemir/data_structures/capstone/telemetry"
)

const maxMessage = 4 << 30 // a checkpoint's state, which arrives in parts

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
	// CheckpointEvery is how many views pass between checkpoints; zero means
	// none are taken, and the log grows for ever. With it, Snapshot must return
	// what Apply has built, the same bytes on every honest replica, and Restore
	// must take such bytes up in its place.
	CheckpointEvery uint64
	Snapshot        func() []byte
	Restore         func(state []byte) error
	Disk            disk.FS // where state is kept; nil means the real disk
	// Fatal, if set, is called in place of a panic when the disk fails. The
	// node must then be closed. It is called with the node locked.
	Fatal func(error)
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
	config  Config
	done    context.Context
	stop    context.CancelFunc
	workers sync.WaitGroup

	mu      sync.Mutex // also guards the state machine
	node    *hotstuff.Node
	peers   map[string]peer
	dialled int // how many changes' members have been
	closed  bool

	parts outbox.Assembler
}

// Open recovers the replica's state from its directory and starts it.
func Open(config Config) (*Node, error) {
	if config.Tick == 0 {
		config.Tick = 100 * time.Millisecond
	}
	storage, err := hotstuff.OpenFileStorageOn(disk.Or(config.Disk), config.Dir)
	if err != nil {
		return nil, err
	}
	node, err := hotstuff.New(hotstuff.Config{ID: config.ID, Replicas: config.Replicas,
		Admin: config.Admin, Key: config.Key, Storage: storage,
		CheckpointEvery: config.CheckpointEvery, Fatal: config.Fatal})
	if err != nil {
		storage.Close()
		return nil, err
	}
	n := &Node{id: config.ID, storage: storage, node: node, config: config,
		client: &http.Client{Timeout: 10 * time.Second, Transport: telemetry.Transport(config.Transport)},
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
	url := "http://" + address + "/hotstuff"
	n.workers.Go(func() {
		outbox.Deliver(n.done, n.client, queue, func(m hotstuff.Message) (string, any) { return url, m }, nil)
	})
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
	if state, ok := n.node.Restored(); ok {
		// Carrying on from some other state would give wrong answers.
		if err := n.config.Restore(state); err != nil {
			n.fail(err)
			return
		}
	}
	for _, block := range n.node.Committed() {
		n.config.Apply(block.Commands)
		if n.node.Due(block) {
			n.node.Checkpoint(block, n.config.Snapshot())
		}
	}
	for changes := n.node.Changes(); n.dialled < len(changes); n.dialled++ {
		for id, m := range changes[n.dialled].Members {
			n.dial(id, m.Address)
		}
	}
	messages = append(messages, n.node.Messages()...) // of checkpoints
	for _, m := range messages {
		select { // never block: consensus copes with lost messages
		case n.peers[m.To].queue <- m: // nil, so never, if there is no address
		default:
		}
	}
}

// fail stops the replica from doing anything more.
func (n *Node) fail(err error) {
	if n.config.Fatal == nil {
		panic(fmt.Sprintf("hotstuff %s: %v", n.id, err))
	}
	n.closed = true
	n.config.Fatal(err)
}

// Reconfigure queues a change to the replica set. Like Submit, it must be
// called from within Locked.
func (n *Node) Reconfigure(change hotstuff.Change) error { return n.node.Reconfigure(change) }

// Changes returns the changes committed so far, oldest first. It must be called
// from within Locked.
func (n *Node) Changes() []hotstuff.Change { return n.node.Changes() }

// Member reports whether this replica is in the current set. It must be called
// from within Locked.
func (n *Node) Member() bool { return n.node.Member() }

// Submit queues a command to be ordered. It must be called from within Locked.
func (n *Node) Submit(command []byte) { n.node.Submit(command) }

// ServeHTTP takes a message from another replica.
func (n *Node) ServeHTTP(w http.ResponseWriter, request *http.Request) {
	var m hotstuff.Message
	data, whole, err := n.parts.Read(w, request, maxMessage)
	if err == nil && !whole {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if err == nil {
		err = gobs.Decode(data, &m)
	}
	if err != nil {
		http.Error(w, "bad message", http.StatusBadRequest)
		return
	}
	n.Locked(func() { n.node.Step(m) })
	w.WriteHeader(http.StatusNoContent)
}
