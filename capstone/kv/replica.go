package kv

import (
	"bytes"
	"context"
	"encoding/gob"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/raft"
)

// ErrNotLeader means the command was certainly not applied here.
var ErrNotLeader = errors.New("not the leader")

type waiter struct {
	term uint64
	done chan outcome
}

type outcome struct {
	result Result
	err    error
}

// replica is this process's member of one shard's Raft group.
type replica struct {
	mu            sync.Mutex
	node          *raft.Node
	storage       *raft.FileStorage
	machine       *Machine
	pending       map[uint64]waiter // by log index
	send          func(raft.Message)
	snapshotEvery uint64
	closed        bool
}

func openReplica(dir string, config raft.Config, send func(raft.Message), snapshotEvery uint64) (*replica, error) {
	storage, err := raft.OpenFileStorage(filepath.Join(dir, "raft"))
	if err != nil {
		return nil, err
	}
	machine, err := openMachine(filepath.Join(dir, "data"))
	if err != nil {
		return nil, err
	}
	config.Storage = storage
	node, err := raft.New(config)
	if err != nil {
		return nil, err
	}
	r := &replica{node: node, storage: storage, machine: machine, pending: map[uint64]waiter{},
		send: send, snapshotEvery: snapshotEvery}
	r.drain()
	return r, nil
}

func (r *replica) tick() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.closed {
		r.node.Tick()
		r.drain()
	}
}

func (r *replica) step(m raft.Message) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.closed {
		r.node.Step(m)
		r.drain()
	}
}

func (r *replica) leader() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.node.Leader()
}

// execute replicates a command and waits until it has been applied. If ctx ends
// first, the outcome is unknown: the command may still commit.
func (r *replica) execute(ctx context.Context, c Command) (Result, error) {
	var buffer bytes.Buffer
	if err := gob.NewEncoder(&buffer).Encode(c); err != nil {
		return Result{}, err
	}
	done := make(chan outcome, 1)

	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return Result{}, ErrNotLeader
	}
	index, term, ok := r.node.Propose(buffer.Bytes())
	if !ok {
		r.mu.Unlock()
		return Result{}, ErrNotLeader
	}
	if old, taken := r.pending[index]; taken { // from an earlier term
		old.done <- outcome{err: ErrNotLeader}
	}
	r.pending[index] = waiter{term, done}
	r.drain()
	r.mu.Unlock()

	select {
	case o := <-done:
		return o.result, o.err
	case <-ctx.Done():
		return Result{}, ctx.Err()
	}
}

// drain carries out what the node asked for. The caller holds r.mu (or has the
// only reference). A replica that cannot apply the log must not carry on.
func (r *replica) drain() {
	for _, m := range r.node.Messages() {
		r.send(m)
	}
	snapshot, entries := r.node.Committed()
	if snapshot != nil {
		r.must(r.machine.Restore(snapshot.Index, snapshot.Data))
	}
	for _, e := range entries {
		result, err := r.machine.Apply(e.Index, e.Command)
		r.must(err)
		if w, ok := r.pending[e.Index]; ok {
			delete(r.pending, e.Index)
			if w.term == e.Term {
				w.done <- outcome{result: result}
			} else { // another leader's entry took this place
				w.done <- outcome{err: ErrNotLeader}
			}
		}
	}
	r.compact(entries)
}

func (r *replica) compact(applied []raft.Entry) {
	if len(applied) == 0 {
		return
	}
	last := applied[len(applied)-1].Index
	// After a restart the stored state can be ahead of the replayed log. A
	// snapshot is only valid once the two are at the same index.
	if r.machine.applied != last || last < r.node.SnapshotIndex()+r.snapshotEvery {
		return
	}
	data, err := r.machine.Snapshot()
	r.must(err)
	r.must(r.node.Compact(last, data))
}

func (r *replica) must(err error) {
	if err != nil {
		panic(fmt.Sprintf("replica: %v", err))
	}
}

func (r *replica) close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.closed = true
	return errors.Join(r.storage.Close(), r.machine.db.Close())
}

// requestTimeout bounds how long a client request waits for a commit.
const requestTimeout = 5 * time.Second
