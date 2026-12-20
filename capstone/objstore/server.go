// Package objstore is an object store that survives lost disks without keeping
// whole copies. Each object is cut into shards with a Reed-Solomon code and
// spread over the nodes; which shards make up which object is replicated with
// Raft among a few of them, which can be replaced. Any number of others can
// join, found by gossip.
// Every node checks its own shards and rebuilds what is missing, and the shards
// of a node that stays silent are given to another.
//
// There is no authentication or TLS: run it only on a trusted network.
package objstore

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash/fnv"
	"maps"
	mathrand "math/rand/v2"
	"net/http"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	fsys "github.com/muratcanozdemir/data_structures/capstone/disk"
	"github.com/muratcanozdemir/data_structures/capstone/erasure"
	"github.com/muratcanozdemir/data_structures/capstone/gobs"
	"github.com/muratcanozdemir/data_structures/capstone/gossip"
	"github.com/muratcanozdemir/data_structures/capstone/group"
	"github.com/muratcanozdemir/data_structures/capstone/jsonhttp"
	"github.com/muratcanozdemir/data_structures/capstone/telemetry"
)

const (
	metadata       = "meta" // the Raft group
	maxObject      = 8 << 20
	maxCall        = 2 * maxObject // a shard in JSON
	maxName        = 1024
	virtualNodes   = 100
	requestTimeout = 5 * time.Second
)

// Config is the same for every node.
type Config struct {
	// Nodes keep the metadata at first, as well as shards, and are how others
	// find the store. They must never be edited once it has started: who keeps
	// the metadata now is in the Raft log. Other nodes join by name and address.
	Nodes  map[string]string `json:"nodes"`  // node ID -> host:port
	Data   int               `json:"data"`   // shards that hold the object
	Parity int               `json:"parity"` // shards that may be lost
	// Write is how many shards must be on disk before an object is
	// acknowledged: at least Data, and at most Data+Parity.
	Write int `json:"write"`
	// Seeds are further nodes to find the store through, for when those in
	// Nodes are gone. They may be changed at any time.
	Seeds map[string]string `json:"seeds,omitempty"`
}

// Options tune timing and testing. Zero values select the defaults.
type Options struct {
	group.Options
	CallTimeout time.Duration // for one node to answer another
	ScrubEvery  time.Duration // negative: only when Scrub is called
	// Address is where others can reach this node. Only a node that is not in
	// the config needs one.
	Address      string
	GossipEvery  time.Duration // negative: only when Gossip is called
	SuspectAfter time.Duration // of silence, before new shards go elsewhere
	DeadAfter    time.Duration // of silence, before its shards are moved
	// ReplaceAfter is the silence before a node that keeps the metadata is
	// replaced. Negative: only by hand.
	ReplaceAfter time.Duration
	NewVersion   func() string // hexadecimal, never repeating
}

// Server is one node.
type Server struct {
	id      string
	config  Config
	options Options
	code    *erasure.Code
	host    *group.Host // the node's part in the metadata, if it has one
	began   time.Time
	disk    disk
	client  *http.Client
	done    context.Context
	stop    context.CancelFunc
	workers sync.WaitGroup

	detector *gossip.Detector
	turn     atomic.Uint64 // for sending clients on, one node after another

	bookPath string
	saving   sync.Mutex // held while the book is written

	mu        sync.Mutex        // guards the next three
	closed    bool              // no work starts during Close
	addresses map[string]string // of nodes not in the config, as heard
	heard     []string          // who keeps the metadata, as last heard
	scrubbing chan struct{}     // holds one token: a scrub at a time
	stale     map[string]int    // how many scrubs a pending version has lasted
}

// Open recovers this node's state from dir and starts it.
func Open(id, dir string, config Config, options Options) (*Server, error) {
	code, err := erasure.New(config.Data, config.Parity)
	if err != nil {
		return nil, err
	}
	if config.Write < config.Data || config.Write > code.Shards() || len(config.Nodes) == 0 {
		return nil, errors.New("objstore: need data <= write <= data+parity, and nodes")
	}
	_, member := config.Nodes[id]
	if !member && options.Address == "" {
		return nil, errors.New("objstore: a node that is not in the config needs an address")
	}
	if options.GossipEvery == 0 {
		options.GossipEvery = time.Second
	}
	if options.SuspectAfter == 0 {
		options.SuspectAfter = 10 * time.Second
	}
	if options.DeadAfter == 0 {
		options.DeadAfter = 10 * time.Minute
	}
	if options.ReplaceAfter == 0 {
		options.ReplaceAfter = 30 * time.Minute
	}
	if options.CallTimeout == 0 {
		options.CallTimeout = 2 * time.Second
	}
	if options.ScrubEvery == 0 {
		options.ScrubEvery = 30 * time.Second
	}
	if options.NewVersion == nil {
		options.NewVersion = func() string {
			b := make([]byte, 16)
			rand.Read(b)
			return hex.EncodeToString(b)
		}
	}
	s := &Server{id: id, config: config, options: options, code: code, began: time.Now(),
		disk: disk{fsys.Or(options.Disk), filepath.Join(dir, "shards")}, bookPath: filepath.Join(dir, "meta", "book"), client: &http.Client{Transport: telemetry.Transport(options.Transport)},
		stale: map[string]int{}, scrubbing: make(chan struct{}, 1), addresses: map[string]string{}}
	s.done, s.stop = context.WithCancel(context.Background())
	members := slices.Sorted(maps.Keys(config.Nodes))
	s.detector = gossip.New(id, slices.DeleteFunc(slices.Clone(members),
		func(m string) bool { return m == id }), options.SuspectAfter)
	s.detector.Join = true
	if options.Seed != 0 {
		hash := fnv.New64a()
		hash.Write([]byte(id))
		s.detector.Rand = mathrand.New(mathrand.NewPCG(options.Seed, hash.Sum64()))
	}
	s.heard = members
	if err := s.openBook(); err != nil {
		return nil, err
	}
	if !member {
		s.addresses[id] = options.Address
	}
	if s.host, err = s.openMetadata(filepath.Join(dir, "meta")); err != nil {
		return nil, err
	}
	s.disk.clearTemporaries()
	s.host.Start()
	if options.GossipEvery > 0 {
		s.workers.Go(func() {
			ticker := time.NewTicker(options.GossipEvery)
			defer ticker.Stop()
			for {
				select {
				case <-ticker.C:
					s.Gossip(s.done) // another peer next time
				case <-s.done.Done():
					return
				}
			}
		})
	}
	if options.ScrubEvery > 0 {
		s.workers.Go(func() {
			ticker := time.NewTicker(options.ScrubEvery)
			defer ticker.Stop()
			for {
				select {
				case <-ticker.C:
					s.Scrub(s.done) // what fails now is tried next time
				case <-s.done.Done():
					return
				}
			}
		})
	}
	return s, nil
}

// spawn runs work in the background, unless the node is closing.
func (s *Server) spawn(work func()) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.closed {
		s.workers.Go(work)
	}
	return !s.closed
}

// openMetadata opens this node's replica of the metadata. One that is not in the
// config stays silent until it is added. Metadata and shards are kept apart, as
// they would be on separate disks: a node that lost its Raft log could not
// safely come back.
func (s *Server) openMetadata(dir string) (*group.Host, error) {
	nodes := maps.Clone(s.config.Nodes)
	if _, ok := nodes[s.id]; !ok {
		nodes[s.id] = s.options.Address
	}
	options := s.options.Options
	options.Resolve = s.address
	host, err := group.New(s.id, nodes, options)
	if err != nil {
		return nil, err
	}
	if err := host.Add(metadata, slices.Sorted(maps.Keys(s.config.Nodes)), dir, newMachine()); err != nil {
		host.Close()
		return nil, err
	}
	return host, nil
}

// leader is the metadata leader as far as this node knows, or "".
func (s *Server) leader() string { return s.host.Leader(metadata) }

// Close stops the node. Everything acknowledged is already on disk.
func (s *Server) Close() error {
	s.mu.Lock()
	again := s.closed
	s.closed = true
	s.mu.Unlock()
	if again {
		return nil
	}
	s.stop()
	s.workers.Wait()
	// A scrub may be running that someone else started. Wait for it to stop,
	// and keep its place, so that no other begins.
	s.scrubbing <- struct{}{}
	return s.host.Close()
}

// closing refuses a proposal from a node that is being closed. Requests and
// scrubs it was in the middle of may still be running, and what they proposed
// would or would not reach the log according to how far Close had got.
func (s *Server) closing() error {
	if s.done.Err() != nil {
		return fmt.Errorf("%w: %w", group.ErrNotLeader, errClosing)
	}
	return nil
}

// execute runs a metadata command through Raft. Only the leader can.
func (s *Server) execute(ctx context.Context, c command) (result, error) {
	if err := s.closing(); err != nil {
		return result{}, err
	}
	encoded, err := gobs.Encode(c)
	if err != nil {
		return result{}, err
	}
	applied, err := s.host.Execute(ctx, metadata, encoded)
	out, _ := applied.(result)
	return out, err
}

// ANCHOR: put

var errTooFewStored = errors.New("too few nodes stored their shard")

// put writes a new version: register it, spread the shards, then commit. Until
// the commit, readers see the old version.
func (s *Server) put(ctx context.Context, name string, data []byte) error {
	version := s.options.NewVersion()
	if _, err := s.execute(ctx, command{Op: opBegin, Name: name, Version: version}); err != nil {
		return fmt.Errorf("%w: %w", errNothingHappened, err)
	}
	shards := s.code.Encode(data)
	manifest := Manifest{Name: name, Version: version, Size: len(data), Hash: sha256.Sum256(data),
		Nodes: s.preference(version)}
	if len(manifest.Nodes) < len(shards) {
		s.execute(ctx, command{Op: opAbort, Version: version})
		return fmt.Errorf("%w: %d nodes are known, %d needed", errNothingHappened, len(manifest.Nodes), len(shards))
	}
	manifest.Nodes = manifest.Nodes[:len(shards)]
	stored := make(chan error, len(shards))
	for i, shard := range shards {
		manifest.Shards = append(manifest.Shards, sha256.Sum256(shard))
		// Writes go on after enough have answered, so that a slow node
		// still gets its shard.
		if !s.spawn(func() { stored <- s.store(s.done, manifest.Nodes[i], shardID{version, i}, shard) }) {
			stored <- errClosing
		}
	}
	good, bad := 0, 0
	for good < s.config.Write {
		select {
		case err := <-stored:
			if err == nil {
				good++
			} else if bad++; bad > len(shards)-s.config.Write {
				s.execute(ctx, command{Op: opAbort, Version: version}) // or a scrub will
				return fmt.Errorf("%w: %w", errNothingHappened, errTooFewStored)
			}
		case <-ctx.Done():
			return fmt.Errorf("%w: %w", errNothingHappened, ctx.Err())
		}
	}
	out, err := s.execute(ctx, command{Op: opCommit, Name: name, Version: version, Manifest: manifest})
	switch {
	case errors.Is(err, group.ErrNotLeader):
		return fmt.Errorf("%w: %w", errNothingHappened, err)
	case err == nil && !out.OK:
		return fmt.Errorf("%w: the write took too long and was abandoned", errNothingHappened)
	}
	return err
}

// ANCHOR_END: put

// errNothingHappened marks failures after which the object is certainly as it
// was before.
var errNothingHappened = errors.New("not done")

var (
	errNotFound = errors.New("no such object")
	errClosing  = errors.New("shutting down")
)

// ANCHOR: get

// get reads the current version. Its shards may be removed by a newer write
// while they are being fetched, so a failure is tried once more.
func (s *Server) get(ctx context.Context, name string) ([]byte, error) {
	for attempt := 0; ; attempt++ {
		out, err := s.execute(ctx, command{Op: opGet, Name: name})
		if err != nil {
			return nil, err
		}
		if !out.OK {
			return nil, errNotFound
		}
		m := out.Manifest
		shards, err := s.gather(ctx, m, -1)
		if err == nil {
			err = s.code.Reconstruct(shards)
		}
		if err == nil {
			data := s.code.Join(shards, m.Size)
			if sha256.Sum256(data) == m.Hash {
				return data, nil
			}
			err = errors.New("the object does not match its hash")
		}
		if attempt > 0 {
			return nil, err
		}
	}
}

// gather fetches shards until there are enough to rebuild from, leaving out the
// one at index skip. A shard that does not match its hash counts as lost.
//
// It asks the nodes the manifest names. If they do not have enough, it asks all
// the others: a shard given to a new holder may still be only with an old one.
func (s *Server) gather(ctx context.Context, m Manifest, skip int) ([][]byte, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel() // the stragglers are not needed
	shards, found := make([][]byte, len(m.Nodes)), 0
	type source struct {
		index int
		node  string
	}
	// ask fetches from all the sources at once, until there are enough shards
	// or all have answered.
	ask := func(sources []source) error {
		type fetched struct {
			index int
			data  []byte
		}
		replies := make(chan fetched, len(sources))
		for _, from := range sources {
			started := s.spawn(func() {
				data, err := s.fetch(ctx, from.node, shardID{m.Version, from.index})
				if err != nil || sha256.Sum256(data) != m.Shards[from.index] {
					data = nil
				}
				replies <- fetched{from.index, data}
			})
			if !started {
				return errClosing
			}
		}
		for asked := len(sources); asked > 0 && found < s.config.Data; asked-- {
			select {
			case r := <-replies:
				if r.data != nil && shards[r.index] == nil {
					shards[r.index] = r.data
					found++
				}
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		return nil
	}
	var assigned []source
	for i, node := range m.Nodes {
		if i != skip {
			assigned = append(assigned, source{i, node})
		}
	}
	if err := ask(assigned); err != nil {
		return nil, err
	}
	if found < s.config.Data {
		var elsewhere []source
		for _, node := range s.preference(m.Version) {
			for i := range m.Nodes {
				if shards[i] == nil && node != m.Nodes[i] {
					elsewhere = append(elsewhere, source{i, node})
				}
			}
		}
		if err := ask(elsewhere); err != nil {
			return nil, err
		}
	}
	if found < s.config.Data {
		return nil, erasure.ErrTooFew
	}
	return shards, nil
}

// ANCHOR_END: get

// Calls between nodes. A node's own shards need no call.

type stored struct {
	shardID
	Data []byte `json:"data"`
}

func (s *Server) store(ctx context.Context, node string, id shardID, data []byte) error {
	if node == s.id {
		return s.disk.write(id, data)
	}
	ctx, cancel := context.WithTimeout(ctx, s.options.CallTimeout)
	defer cancel()
	return s.call(ctx, node, "/shard/put", stored{id, data}, nil)
}

func (s *Server) fetch(ctx context.Context, node string, id shardID) (_ []byte, err error) {
	ctx, end := fetches.Within(ctx)
	defer end(&err)
	if node == s.id {
		return s.disk.read(id)
	}
	var out stored
	ctx, cancel := context.WithTimeout(ctx, s.options.CallTimeout)
	defer cancel()
	err = s.call(ctx, node, "/shard/get", id, &out)
	return out.Data, err
}

// call posts in to another node and reads the answer into out, if given. The
// context says how long to wait.
func (s *Server) call(ctx context.Context, node, path string, in, out any) error {
	return jsonhttp.Call(ctx, s.client, http.MethodPost, "http://"+s.address(node)+path, in, out, 0)
}
