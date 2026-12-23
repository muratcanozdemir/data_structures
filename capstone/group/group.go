// Package group runs Raft groups over HTTP. One Host is one process, which can
// belong to many groups, each replicating its own state machine.
package group

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"math/rand/v2"
	"net/http"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/disk"
	"github.com/muratcanozdemir/data_structures/capstone/gobs"
	"github.com/muratcanozdemir/data_structures/capstone/outbox"
	"github.com/muratcanozdemir/data_structures/capstone/raft"
	"github.com/muratcanozdemir/data_structures/capstone/telemetry"
)

// ErrNotLeader means the command was certainly not applied here.
var ErrNotLeader = errors.New("not the leader")

// maxMessage is a bound on what a peer can make this node hold. A message of any
// size arrives in parts, so it need only be larger than any snapshot.
const maxMessage = 4 << 30

// Machine is a replicated state machine. A Machine that survives restarts
// reports how far it got in Applied; one held in memory reports zero and is
// rebuilt from the snapshot and log.
type Machine interface {
	Apply(index uint64, command []byte) (any, error) // command is empty for a no-op
	Applied() uint64
	Snapshot() ([]byte, error)
	Restore(index uint64, snapshot []byte) error // ignore if not newer than Applied
	Close() error
}

// Options tune timing and testing. Zero values select the defaults.
type Options struct {
	Tick          time.Duration
	SnapshotEvery uint64 // entries between snapshots
	// Blocked simulates a partition: no message passes between the two.
	Blocked func(from, to string) bool
	// Transport carries messages to peers; nil means real HTTP.
	Transport http.RoundTripper
	// Clock is a monotonic clock, for measuring how long has passed: what it
	// reads means nothing by itself. Nil means this process's.
	Clock func() time.Duration
	// Stalled, if set, is asked before each tick whether to miss it, which
	// simulates a paused process.
	Stalled func() bool
	Seed    uint64  // makes election timeouts repeatable; zero means random
	Disk    disk.FS // where state is kept; nil means the real disk
	// Resolve gives the address of a node that was not in New's list, or "" if
	// it is not known. It is called from many goroutines.
	Resolve func(id string) string
	// Wake, if set, is given the waking of each caller of Execute or Change in
	// place of its being done at once. One commit can free several callers, which
	// would then run side by side; a simulator lets them go one at a time. It is
	// called with the group locked, so it must only put wake aside.
	Wake func(wake func())
	// Fatal, if set, is called in place of a panic when a replica cannot keep
	// its state: its disk has failed, or it cannot apply its log. The host must
	// then be closed. It is called with the group locked, so it must only put
	// the news aside.
	Fatal func(error)
}

type waiter struct {
	term uint64
	done chan outcome
}

type outcome struct {
	result any
	err    error
}

type replica struct {
	mu      sync.Mutex
	node    *raft.Node
	storage *raft.FileStorage
	machine Machine
	pending map[uint64]waiter // by log index
	closed  bool
	failed  bool // it could not apply its log, and so does nothing more
}

type envelope struct {
	group   string
	message raft.Message
}

// Host is safe for concurrent use once started.
type Host struct {
	id       string
	nodes    map[string]string // ID -> host:port
	options  Options
	replicas map[string]*replica
	client   *http.Client
	parts    outbox.Assembler
	stop     context.CancelFunc
	done     context.Context
	workers  sync.WaitGroup

	mu     sync.Mutex               // guards queues, and starting their workers
	queues map[string]chan envelope // by the node they lead to
}

// New creates a host with no groups. Add them, then call Start.
func New(id string, nodes map[string]string, options Options) (*Host, error) {
	if _, ok := nodes[id]; !ok {
		return nil, fmt.Errorf("node %q is not in the config", id)
	}
	if options.Tick == 0 {
		options.Tick = 100 * time.Millisecond
	}
	if options.SnapshotEvery == 0 {
		options.SnapshotEvery = 10_000
	}
	h := &Host{id: id, nodes: nodes, options: options, replicas: map[string]*replica{},
		queues: map[string]chan envelope{},
		client: &http.Client{Timeout: 10 * time.Second, Transport: telemetry.Transport(options.Transport)}}
	h.done, h.stop = context.WithCancel(context.Background())
	return h, nil
}

// Add gives this host a replica of a group, recovering its Raft state from dir.
// members are the voters the group was first formed with. A host that is not
// one of them waits until it is added by Change. The host closes the machine
// when it is closed.
func (h *Host) Add(name string, members []string, dir string, machine Machine) error {
	for _, member := range members {
		if _, ok := h.nodes[member]; !ok {
			return fmt.Errorf("group %q lists unknown node %q", name, member)
		}
	}
	storage, err := raft.OpenFileStorageOn(disk.Or(h.options.Disk), filepath.Join(dir, "raft"))
	if err != nil {
		return err
	}
	peers := slices.DeleteFunc(slices.Clone(members), func(m string) bool { return m == h.id })
	config := raft.Config{ID: h.id, Peers: peers, Join: !slices.Contains(members, h.id), Storage: storage,
		Fatal: h.options.Fatal}
	if h.options.Seed != 0 {
		hash := fnv.New64a()
		hash.Write([]byte(h.id + "/" + name))
		config.Rand = rand.New(rand.NewPCG(h.options.Seed, hash.Sum64()))
	}
	node, err := raft.New(config)
	if err != nil {
		return err
	}
	h.replicas[name] = &replica{node: node, storage: storage, machine: machine,
		pending: map[uint64]waiter{}}
	return nil
}

// Start begins sending messages and keeping time.
func (h *Host) Start() {
	for id := range h.nodes {
		if id != h.id {
			h.queue(id)
		}
	}
	for name, r := range h.replicas {
		h.locked(name, r, func() {}) // replay what is already on disk
		h.workers.Go(func() {
			ticker := time.NewTicker(h.options.Tick)
			defer ticker.Stop()
			for {
				select {
				case <-ticker.C:
					if h.options.Stalled == nil || !h.options.Stalled() {
						h.locked(name, r, r.node.Tick)
					}
				case <-h.done.Done():
					return
				}
			}
		})
	}
}

// Close stops the host. Everything acknowledged is already on disk.
func (h *Host) Close() error {
	h.mu.Lock()
	h.stop() // no queue is added from here on
	h.mu.Unlock()
	h.workers.Wait()
	var errs []error
	for _, r := range h.replicas {
		r.mu.Lock()
		r.closed = true
		errs = append(errs, r.storage.Close(), r.machine.Close())
		r.mu.Unlock()
	}
	return errors.Join(errs...)
}

// Member reports whether this host is now in the group, as far as it knows.
func (h *Host) Member(name string) bool { return h.Members(name).Contains(h.id) }

// Members returns who this host believes is in a group it has a replica of.
func (h *Host) Members(name string) raft.Membership {
	r := h.replicas[name]
	if r == nil {
		return raft.Membership{}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.node.Members()
}

// Leader returns the leader of a group this host has a replica of, or "".
func (h *Host) Leader(name string) string {
	r := h.replicas[name]
	if r == nil {
		return ""
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.node.Leader()
}

// Read calls read with the group's state machine, with no log entry. The result
// holds only committed data but may be behind if this host was cut off.
func (h *Host) Read(name string, read func(Machine)) bool {
	r := h.replicas[name]
	if r == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	read(r.machine)
	return !r.closed
}

// Execute replicates a command and waits until it has been applied here. If ctx
// ends first the outcome is unknown: the command may still commit.
func (h *Host) Execute(ctx context.Context, name string, command []byte) (_ any, err error) {
	ctx, end := executions.Within(ctx)
	defer end(&err)
	return h.replicate(ctx, name, func(node *raft.Node) (uint64, uint64, error) {
		index, term, ok := node.Propose(command)
		if !ok {
			return 0, 0, ErrNotLeader
		}
		return index, term, nil
	})
}

// Change adds or removes one member of a group and waits for that to commit.
// The server being added must be running, and every host must be able to find
// its address. An error from raft means that nothing was changed.
func (h *Host) Change(ctx context.Context, name string, change raft.Change) error {
	if h.address(change.ID) == "" && change.Type != raft.Remove {
		return fmt.Errorf("%w: unknown node %q", raft.ErrBadChange, change.ID)
	}
	_, err := h.replicate(ctx, name, func(node *raft.Node) (uint64, uint64, error) {
		index, term, err := node.ProposeChange(change)
		if errors.Is(err, raft.ErrNotLeader) {
			err = ErrNotLeader
		}
		return index, term, err
	})
	return err
}

// replicate adds an entry to a group's log and waits until it is applied here.
func (h *Host) replicate(ctx context.Context, name string, propose func(*raft.Node) (index, term uint64, err error)) (any, error) {
	r := h.replicas[name]
	if r == nil {
		return nil, ErrNotLeader
	}
	done := make(chan outcome, 1)
	refused := ErrNotLeader // unless the host is open and Raft accepts it
	h.locked(name, r, func() {
		index, term, err := propose(r.node)
		if refused = err; err != nil {
			return
		}
		if old, taken := r.pending[index]; taken { // from an earlier term
			h.wake(old, outcome{err: ErrNotLeader})
		}
		r.pending[index] = waiter{term, done}
	})
	if refused != nil {
		return nil, refused
	}
	select {
	case o := <-done:
		return o.result, o.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// wake gives a waiting caller its outcome. The channel has room for it, so this
// never blocks.
func (h *Host) wake(w waiter, o outcome) {
	if h.options.Wake == nil {
		w.done <- o
		return
	}
	h.options.Wake(func() { w.done <- o })
}

// locked runs act on the replica and then carries out what its node asks for. A
// replica that cannot apply the log must not carry on.
func (h *Host) locked(name string, r *replica, act func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed || r.failed {
		return
	}
	before := r.node.Leader()
	act()
	if now := r.node.Leader(); now != before {
		leaders.Inc(h.id, name)
		is := 0.0
		if now == h.id {
			is = 1
		}
		leading.Set(is, h.id, name)
	}
	for _, m := range r.node.Messages() {
		h.post(name, m)
	}
	failed := func(err error) bool {
		switch {
		case err == nil:
			return false
		case h.options.Fatal == nil:
			panic(fmt.Sprintf("group %s: %v", name, err))
		}
		r.failed = true
		h.options.Fatal(err)
		return true
	}
	snapshot, entries := r.node.Committed()
	if snapshot != nil {
		if failed(r.machine.Restore(snapshot.Index, snapshot.Data)) {
			return
		}
	}
	for _, e := range entries {
		result, err := r.machine.Apply(e.Index, e.Command)
		if failed(err) {
			return
		}
		if w, ok := r.pending[e.Index]; ok {
			delete(r.pending, e.Index)
			if w.term == e.Term {
				h.wake(w, outcome{result: result})
			} else { // another leader's entry took this place
				h.wake(w, outcome{err: ErrNotLeader})
			}
		}
	}
	if len(entries) == 0 {
		return
	}
	// After a restart a stored machine can be ahead of the replayed log. A
	// snapshot is only valid once the two are at the same index.
	last := entries[len(entries)-1].Index
	if r.machine.Applied() == last && last >= r.node.SnapshotIndex()+h.options.SnapshotEvery {
		data, err := r.machine.Snapshot()
		if !failed(err) {
			failed(r.node.Compact(last, data))
		}
	}
}

func (h *Host) blocked(other string) bool {
	return h.options.Blocked != nil && (h.options.Blocked(h.id, other) || h.options.Blocked(other, h.id))
}

// post never blocks: Raft copes with lost messages by sending again.
func (h *Host) post(name string, m raft.Message) {
	if h.blocked(m.To) {
		return
	}
	select {
	case h.queue(m.To) <- envelope{name, m}:
	default: // full, or closing
	}
}

// queue holds the messages for one node, and is made when first needed. It is
// nil once the host is closing.
func (h *Host) queue(id string) chan<- envelope {
	h.mu.Lock()
	defer h.mu.Unlock()
	queue := h.queues[id]
	if queue == nil && h.done.Err() == nil {
		queue = make(chan envelope, 1024)
		h.queues[id] = queue
		h.workers.Go(func() {
			outbox.Deliver(h.done, h.client, queue, func(e envelope) (string, any) {
				address := h.address(id) // it may have moved
				if address == "" {
					return "", nil
				}
				return "http://" + address + "/raft/" + e.group, e.message
			}, nil)
		})
	}
	return queue
}

// address is where a node answers, or "" if nobody can say.
func (h *Host) address(id string) string {
	if a, ok := h.nodes[id]; ok {
		return a
	}
	if h.options.Resolve != nil {
		return h.options.Resolve(id)
	}
	return ""
}

// ServeRaft handles POST /raft/{group}. It has no authentication.
func (h *Host) ServeRaft(w http.ResponseWriter, request *http.Request) {
	name := request.PathValue("group")
	var m raft.Message
	data, whole, err := h.parts.Read(w, request, maxMessage)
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
	r := h.replicas[name]
	// Who is in the group is Raft's business: this host may be behind.
	if r == nil || h.address(m.From) == "" || m.To != h.id || m.From == h.id {
		http.Error(w, "no such group or node", http.StatusBadRequest)
		return
	}
	h.locked(name, r, func() { r.node.Step(m) })
	w.WriteHeader(http.StatusNoContent)
}
