// Package dynamo is a leaderless key-value store in the style of Amazon's
// Dynamo. It stays writable when nodes fail or the network splits, and repairs
// the differences afterwards. Keys are placed by consistent hashing, replicas
// are stored in LSM trees, writes are versioned with dotted version vectors,
// and replicas converge through read repair, hinted handoff and Merkle trees.
// Failures are detected by gossip.
//
// There is no authentication or TLS: run it only on a trusted network.
package dynamo

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/crdt"
	"github.com/muratcanozdemir/data_structures/capstone/gossip"
	"github.com/muratcanozdemir/data_structures/capstone/lsm"
	"github.com/muratcanozdemir/data_structures/capstone/merkle"
	"github.com/muratcanozdemir/data_structures/capstone/ring"
	"github.com/muratcanozdemir/data_structures/capstone/vclock"
)

// ErrNoQuorum means too few replicas answered. A write may still have been
// stored on some of them, and will then spread.
var ErrNoQuorum = errors.New("not enough replicas answered")

// Config is the same for every node. Zero numbers select N=3, R=2, W=2.
type Config struct {
	Nodes map[string]string `json:"nodes"` // node ID -> host:port
	N     int               `json:"n"`     // replicas per key
	R     int               `json:"r"`     // replicas a read waits for
	W     int               `json:"w"`     // replicas a write waits for
}

// Options tune timing. Zero values select the defaults.
type Options struct {
	GossipEvery time.Duration
	SyncEvery   time.Duration // anti-entropy and hint delivery
	// Blocked simulates a partition: no message passes from one to the other.
	Blocked func(from, to string) bool
}

// Key prefixes inside the LSM tree.
const (
	dataPrefix = "k/"
	hintPrefix = "h/" // h/<intended node>/<key>
)

// Node is one member of the store.
type Node struct {
	id       string
	config   Config
	options  Options
	ring     ring.Ring
	detector *gossip.Detector
	client   *http.Client

	mu sync.Mutex // makes read-modify-write of a record atomic
	db *lsm.DB

	stop    context.CancelFunc
	done    context.Context
	workers sync.WaitGroup
}

// Open recovers the node's data from dir and starts its background repair.
func Open(id, dir string, config Config, options Options) (*Node, error) {
	if config.N == 0 {
		config.N, config.R, config.W = 3, 2, 2
	}
	if _, ok := config.Nodes[id]; !ok {
		return nil, fmt.Errorf("node %q is not in the config", id)
	}
	if config.N > len(config.Nodes) || config.R < 1 || config.R > config.N || config.W < 1 || config.W > config.N {
		return nil, errors.New("need 1 <= r, w <= n <= number of nodes")
	}
	if options.GossipEvery == 0 {
		options.GossipEvery = 500 * time.Millisecond
	}
	if options.SyncEvery == 0 {
		options.SyncEvery = 5 * time.Second
	}
	db, err := lsm.Open(dir, lsm.Options{})
	if err != nil {
		return nil, err
	}
	names := slices.Sorted(maps.Keys(config.Nodes))
	peers := slices.DeleteFunc(slices.Clone(names), func(n string) bool { return n == id })
	n := &Node{
		id: id, config: config, options: options, db: db,
		ring:     ring.New(names, 100),
		detector: gossip.New(id, peers, 8*options.GossipEvery),
		client:   &http.Client{Timeout: time.Second},
	}
	n.done, n.stop = context.WithCancel(context.Background())
	n.every(options.GossipEvery, n.gossipOnce)
	n.every(options.SyncEvery, func() {
		n.DeliverHints()
		if len(peers) > 0 {
			n.Sync(peers[rand.IntN(len(peers))])
		}
	})
	return n, nil
}

func (n *Node) every(interval time.Duration, task func()) {
	n.workers.Go(func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				task()
			case <-n.done.Done():
				return
			}
		}
	})
}

// Close stops the node.
func (n *Node) Close() error {
	n.stop()
	n.workers.Wait()
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.db.Close()
}

// replicas returns the nodes that should hold key.
func (n *Node) replicas(key string) []string {
	return n.ring.Successors(key)[:n.config.N]
}

func (n *Node) load(key string) (Record, error) {
	var r Record
	data, ok, err := n.db.Get(key)
	if err != nil || !ok {
		return r, err
	}
	return r, decode(data, &r)
}

// update changes the record stored under key atomically and returns the result.
func (n *Node) update(key string, change func(Record) Record) (Record, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	r, err := n.load(key)
	if err != nil {
		return r, err
	}
	r = change(r)
	data, err := encode(r)
	if err != nil {
		return r, err
	}
	return r, n.db.Write(lsm.Op{Key: key, Value: data})
}

// Put stores a new value that replaces what past covers. Concurrent writes are
// all kept. It returns the context for a following write.
func (n *Node) Put(key string, value []byte, deleted bool, past vclock.Clock) (vclock.Clock, error) {
	var version Version
	record, err := n.update(dataPrefix+key, func(r Record) Record {
		// The counter must exceed every dot this node has issued for the key.
		counter := max(r.Context()[n.id], past[n.id]) + 1
		version = Version{vclock.Dot{Node: n.id, Counter: counter}, past, value, deleted}
		return Merge(r, Record{Versions: []Version{version}})
	})
	if err != nil {
		return nil, err
	}
	return past.With(version.Dot), n.replicate(key, record)
}

// Add changes a counter. Increments made on both sides of a partition are all
// counted once the sides reconnect.
func (n *Node) Add(key string, delta int64) (int64, error) {
	record, err := n.update(dataPrefix+key, func(r Record) Record {
		if r.Counter == nil {
			c := crdt.NewPNCounter()
			r.Counter = &c
		}
		r.Counter.Add(n.id, delta)
		return r
	})
	if err != nil {
		return 0, err
	}
	return record.Counter.Value(), n.replicate(key, record)
}

// replicate sends a record to the key's other replicas and waits for W copies,
// this node's own included. A replica that cannot be reached is covered by a
// later node on the ring, which keeps a hint to pass the record on.
func (n *Node) replicate(key string, record Record) error {
	order := n.ring.Successors(key)
	spares := make(chan string, len(order))
	for _, node := range order[n.config.N:] {
		spares <- node
	}
	targets := order[:n.config.N]
	acks := make(chan bool, len(targets))
	for _, target := range targets {
		if target == n.id {
			acks <- true
			continue
		}
		go func() {
			// Gossip can be wrong, so it only decides whether to try the replica
			// before the stand-ins or after them; it never rules the replica out.
			suspect := !n.detector.Alive(target)
			if !suspect && n.sendRecord(target, key, record, "") == nil {
				acks <- true
				return
			}
			for {
				select {
				case spare := <-spares:
					var err error
					if spare == n.id {
						err = n.store(key, record, target)
					} else {
						err = n.sendRecord(spare, key, record, target)
					}
					if err == nil {
						acks <- true
						return
					}
				default: // nobody left to stand in
					if suspect && n.sendRecord(target, key, record, "") == nil {
						acks <- true
						return
					}
					n.store(key, record, target) // keep the hint here
					acks <- false
					return
				}
			}
		}()
	}
	// The coordinator counts only if it is one of the replicas or stand-ins.
	stored, failed := 0, 0
	for stored < n.config.W && stored+failed < len(targets) {
		if <-acks {
			stored++
		} else {
			failed++
		}
	}
	if stored < n.config.W {
		return ErrNoQuorum
	}
	return nil
}

// store merges a record in, either as this node's own copy or, if hintFor is
// set, held on behalf of that node.
func (n *Node) store(key string, record Record, hintFor string) error {
	stored := dataPrefix + key
	if hintFor != "" {
		stored = hintPrefix + hintFor + "/" + key
	}
	_, err := n.update(stored, func(old Record) Record { return Merge(old, record) })
	return err
}

// held returns what this node can say about key: its own copy, and anything it
// is keeping for a replica it stood in for.
func (n *Node) held(key string) (Record, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	record, err := n.load(dataPrefix + key)
	for _, replica := range n.replicas(key) {
		if err != nil {
			break
		}
		var hint Record
		hint, err = n.load(hintPrefix + replica + "/" + key)
		record = Merge(record, hint)
	}
	return record, err
}

// Get asks the replicas, merges R answers, and repairs any that were stale. As
// for writes, a replica that cannot be reached is replaced by a later node on
// the ring, so reads stay available too, though a stand-in may know nothing.
func (n *Node) Get(key string) (Record, error) {
	type answer struct {
		node   string
		record Record
		err    error
	}
	order := n.ring.Successors(key)
	answers := make(chan answer, len(order))
	ask := func(target string) {
		go func() {
			a := answer{node: target}
			switch {
			case target == n.id:
				a.record, a.err = n.held(key)
			default:
				a.record, a.err = n.fetchRecord(target, key)
			}
			answers <- a
		}()
	}
	for _, target := range order[:n.config.N] {
		ask(target)
	}
	spare, waiting := n.config.N, n.config.N
	var merged Record
	var good []answer
	for len(good) < n.config.R && waiting > 0 {
		a := <-answers
		waiting--
		if a.err == nil {
			good = append(good, a)
			merged = Merge(merged, a.record)
		} else if spare < len(order) {
			ask(order[spare])
			spare, waiting = spare+1, waiting+1
		}
	}
	if len(good) < n.config.R {
		return merged, ErrNoQuorum
	}
	for _, a := range good {
		// Only real replicas are repaired; stand-ins just hold hints.
		if a.record.digest() == merged.digest() || !slices.Contains(order[:n.config.N], a.node) {
			continue
		}
		if a.node == n.id {
			n.store(key, merged, "")
		} else {
			n.sendRecord(a.node, key, merged, "")
		}
	}
	return merged, nil
}

// PendingHints counts the records still waiting to reach their replica.
func (n *Node) PendingHints() (int, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	all, err := n.db.Dump()
	count := 0
	for key := range all {
		if strings.HasPrefix(key, hintPrefix) {
			count++
		}
	}
	return count, err
}

// DeliverHints passes held records on to their intended replicas.
func (n *Node) DeliverHints() {
	n.mu.Lock()
	all, err := n.db.Dump() // fine for a demo; a real store would index hints
	n.mu.Unlock()
	if err != nil {
		return
	}
	for stored, data := range all {
		rest, ok := strings.CutPrefix(stored, hintPrefix)
		if !ok {
			continue
		}
		target, key, _ := strings.Cut(rest, "/")
		var record Record
		if decode(data, &record) != nil || n.sendRecord(target, key, record, "") != nil {
			continue
		}
		n.mu.Lock()
		// Drop the hint unless it changed while it was being sent.
		if current, err := n.load(stored); err == nil && current.digest() == record.digest() {
			n.db.Write(lsm.Op{Key: stored, Delete: true})
		}
		n.mu.Unlock()
	}
}

// shared returns the records for the keys that both this node and peer hold.
func (n *Node) shared(peer string) (map[string]Record, error) {
	n.mu.Lock()
	all, err := n.db.Dump()
	n.mu.Unlock()
	if err != nil {
		return nil, err
	}
	out := map[string]Record{}
	for stored, data := range all {
		key, ok := strings.CutPrefix(stored, dataPrefix)
		if !ok {
			continue
		}
		holders := n.replicas(key)
		if !slices.Contains(holders, n.id) || !slices.Contains(holders, peer) {
			continue
		}
		var r Record
		if err := decode(data, &r); err != nil {
			return nil, err
		}
		out[key] = r
	}
	return out, nil
}

func tree(records map[string]Record) *merkle.Tree {
	digests := map[string][sha256.Size]byte{}
	for key, r := range records {
		digests[key] = r.digest()
	}
	return merkle.Build(digests)
}

// Sync is one round of anti-entropy: compare Merkle trees with peer and
// exchange the records in the buckets that differ.
func (n *Node) Sync(peer string) error {
	mine, err := n.shared(peer)
	if err != nil {
		return err
	}
	buckets, err := tree(mine).Diff(func(nodes []int) ([]merkle.Hash, error) {
		var hashes []merkle.Hash
		return hashes, n.call(peer, "/internal/tree", treeRequest{n.id, nodes}, &hashes)
	})
	if err != nil || len(buckets) == 0 {
		return err
	}
	request := syncRequest{From: n.id, Buckets: buckets, Records: map[string]Record{}}
	for key, r := range mine {
		if slices.Contains(buckets, merkle.Bucket(key)) {
			request.Records[key] = r
		}
	}
	var theirs map[string]Record
	if err := n.call(peer, "/internal/sync", request, &theirs); err != nil {
		return err
	}
	for key, r := range theirs {
		if err := n.store(key, r, ""); err != nil {
			return err
		}
	}
	return nil
}
