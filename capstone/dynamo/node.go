// Package dynamo is a leaderless key-value store in the style of Amazon's
// Dynamo. It stays writable when nodes fail or the network splits, and repairs
// the differences afterwards. Keys are placed by consistent hashing, replicas
// are stored in LSM trees, writes are versioned with dotted version vectors,
// and replicas converge through read repair, hinted handoff and range-based set
// reconciliation.
// Failures are detected by gossip.
//
// There is no authentication or TLS: run it only on a trusted network.
package dynamo

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"maps"
	"math/rand/v2"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/crdt"
	"github.com/muratcanozdemir/data_structures/capstone/disk"
	"github.com/muratcanozdemir/data_structures/capstone/gossip"
	"github.com/muratcanozdemir/data_structures/capstone/lsm"
	"github.com/muratcanozdemir/data_structures/capstone/reconcile"
	"github.com/muratcanozdemir/data_structures/capstone/ring"
	"github.com/muratcanozdemir/data_structures/capstone/vclock"
)

// ErrNoQuorum means too few replicas answered. A write may still have been
// stored on some of them, and will then spread.
var ErrNoQuorum = errors.New("not enough replicas answered")

var errClosed = errors.New("the node is closed")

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
	// The rest let a test run nodes on a simulated network and disk.
	Transport     http.RoundTripper // nil means the usual one
	Disk          disk.FS           // nil means the real one
	MemtableBytes int               // when the store flushes to a new table
	Seed          uint64            // makes the choice of peers repeatable
}

// Key prefixes inside the LSM tree.
const (
	dataPrefix = "k/"
	hintPrefix = "h/" // h/<intended node>/<key>
)

// Limits on one anti-entropy message. What is left out still differs, so a later
// round finds it again.
const (
	maxBatch  = 8 << 20 // bytes of records
	maxRanges = 4096
	maxTurns  = 32 // request and reply pairs in one round
)

// Node is one member of the store.
type Node struct {
	id       string
	config   Config
	options  Options
	ring     ring.Ring
	detector *gossip.Detector
	client   *http.Client

	mu     sync.Mutex // makes read-modify-write of a record atomic
	db     *lsm.DB
	closed bool // no request still running may write any more
	// What background repair needs to know of the store, kept up to date under
	// mu so that it never has to read all of it.
	shared map[string]*reconcile.Set // peer -> digests of the keys both hold
	hints  map[string]bool           // stored keys of the records held for others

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
	db, err := lsm.Open(dir, lsm.Options{Disk: options.Disk, MemtableBytes: options.MemtableBytes})
	if err != nil {
		return nil, err
	}
	names := slices.Sorted(maps.Keys(config.Nodes))
	peers := slices.DeleteFunc(slices.Clone(names), func(n string) bool { return n == id })
	n := &Node{
		id: id, config: config, options: options, db: db,
		ring:     ring.New(names, 100),
		detector: gossip.New(id, peers, 8*options.GossipEvery),
		client:   &http.Client{Timeout: time.Second, Transport: options.Transport},
	}
	n.shared, n.hints = map[string]*reconcile.Set{}, map[string]bool{}
	for _, peer := range peers {
		n.shared[peer] = &reconcile.Set{}
	}
	if err := n.indexAll(); err != nil {
		db.Close()
		return nil, err
	}
	n.done, n.stop = context.WithCancel(context.Background())
	pick := rand.IntN
	if options.Seed != 0 {
		own := fnv.New64a()
		own.Write([]byte(id))
		n.detector.Rand = rand.New(rand.NewPCG(options.Seed, own.Sum64()))
		pick = rand.New(rand.NewPCG(own.Sum64(), options.Seed)).IntN
	}
	n.every(options.GossipEvery, n.gossipOnce)
	n.every(options.SyncEvery, func() {
		n.DeliverHints()
		if len(peers) > 0 {
			n.Sync(peers[pick(len(peers))])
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
	n.mu.Lock()
	n.closed = true
	n.mu.Unlock()
	n.stop()
	n.workers.Wait()
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.db.Close()
}

// indexAll reads the whole store, once, when it is opened.
func (n *Node) indexAll() error {
	all, err := n.db.Dump()
	if err != nil {
		return err
	}
	for stored, data := range all {
		var r Record
		if err := decode(data, &r); err != nil {
			return err
		}
		n.index(stored, r)
	}
	return nil
}

// index notes that r is now stored under stored.
func (n *Node) index(stored string, r Record) {
	if strings.HasPrefix(stored, hintPrefix) {
		n.hints[stored] = true
		return
	}
	key, ok := strings.CutPrefix(stored, dataPrefix)
	if !ok {
		return
	}
	// A coordinator may keep a copy of a key it is not a replica of. Such a
	// copy is shared with nobody.
	holders := n.replicas(key)
	if !slices.Contains(holders, n.id) {
		return
	}
	digest := r.digest()
	for _, holder := range holders {
		if holder != n.id {
			n.shared[holder].Put(key, digest[:])
		}
	}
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
	if n.closed {
		return Record{}, errClosed
	}
	r, err := n.load(key)
	if err != nil {
		return r, err
	}
	r = change(r)
	data, err := encode(r)
	if err != nil {
		return r, err
	}
	if err := n.db.Write(lsm.Op{Key: key, Value: data}); err != nil {
		return r, err
	}
	n.index(key, r)
	return r, nil
}

// Put stores a new value that replaces what past covers. Concurrent writes are
// all kept. It returns the context for a following write.
func (n *Node) Put(key string, value []byte, deleted bool, past vclock.Clock) (vclock.Clock, error) {
	var version Version
	record, err := n.update(dataPrefix+key, func(r Record) Record {
		// The counter must exceed every dot the actor has issued for the key.
		actor := n.actor(r, past)
		counter := max(r.Context()[actor], past[actor]) + 1
		version = Version{vclock.Dot{Node: actor, Counter: counter}, past, value, deleted}
		return Merge(r, Record{Versions: []Version{version}})
	})
	if err != nil {
		return nil, err
	}
	return past.With(version.Dot), n.replicate(key, record)
}

// actor names the dot of this node's next write. A vector clock that covers a
// dot covers all the earlier ones of the same name, and the clock a write
// returns must not cover a value its writer never saw. So while such a value is
// still here, the write goes under another name. There are only ever as many
// names as there have been such values at once.
func (n *Node) actor(r Record, past vclock.Clock) string {
	name := n.id
	for i := 1; slices.ContainsFunc(r.Versions, func(v Version) bool {
		return v.Dot.Node == name && !past.Covers(v.Dot)
	}); i++ {
		name = fmt.Sprintf("%s#%d", n.id, i)
	}
	return name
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
		// Gossip can be wrong, so it only decides whether to try the replica
		// before the stand-ins or after them; it never rules the replica out.
		// A suspect's first stand-in is taken here, in ring order.
		suspect, first := !n.detector.Alive(target), ""
		if suspect {
			select {
			case first = <-spares:
			default:
			}
		}
		go func() {
			if !suspect && n.sendRecord(target, key, record, "") == nil {
				acks <- true
				return
			}
			for {
				spare := first
				first = ""
				if spare == "" {
					select {
					case spare = <-spares:
					default:
					}
				}
				if spare != "" {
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
				} else { // nobody left to stand in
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

// Local returns what this node alone holds for key.
func (n *Node) Local(key string) (Record, error) { return n.held(key) }

// Replicas returns the nodes that should hold key.
func (n *Node) Replicas(key string) []string { return slices.Clone(n.replicas(key)) }

// PendingHints counts the records still waiting to reach their replica.
func (n *Node) PendingHints() (int, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	return len(n.hints), nil
}

// DeliverHints passes held records on to their intended replicas.
func (n *Node) DeliverHints() {
	n.mu.Lock()
	held := slices.Sorted(maps.Keys(n.hints))
	n.mu.Unlock()
	for _, stored := range held {
		rest := strings.TrimPrefix(stored, hintPrefix)
		target, key, _ := strings.Cut(rest, "/")
		n.mu.Lock()
		record, err := n.load(stored)
		n.mu.Unlock()
		if err != nil || n.sendRecord(target, key, record, "") != nil {
			continue
		}
		n.mu.Lock()
		// Drop the hint unless it changed while it was being sent.
		if current, err := n.load(stored); err == nil && current.digest() == record.digest() {
			if n.db.Write(lsm.Op{Key: stored, Delete: true}) == nil {
				delete(n.hints, stored)
			}
		}
		n.mu.Unlock()
	}
}

// Sync is one round of anti-entropy with peer: range-based set reconciliation of
// the keys both hold, exchanging the records that differ.
func (n *Node) Sync(peer string) error {
	n.mu.Lock()
	set := n.shared[peer]
	var message syncMessage
	if set != nil {
		message = syncMessage{From: n.id, Ranges: set.Start()}
	}
	n.mu.Unlock()
	if set == nil {
		return fmt.Errorf("%q is not a peer", peer)
	}
	for range maxTurns {
		var reply syncMessage
		if err := n.call(peer, "/internal/sync", message, &reply); err != nil {
			return err
		}
		var err error
		if message, err = n.answer(peer, reply); err != nil || message.empty() {
			return err
		}
	}
	return nil // concurrent writes can keep a round going; the next one goes on
}

// answer takes in one message from peer and returns what to say back. Both sides
// of a round use it.
func (n *Node) answer(peer string, m syncMessage) (syncMessage, error) {
	out := syncMessage{From: n.id}
	records := map[string]Record{}
	size := 0
	add := func(key string, r Record) {
		if size < maxBatch {
			records[key], size = r, size+len(key)+r.size()
		}
	}
	incoming := map[string]Record{}
	if len(m.Records) > 0 {
		if err := decode(m.Records, &incoming); err != nil {
			return out, err
		}
	}
	// In order, so that the same message does the same things to the disk.
	for _, key := range slices.Sorted(maps.Keys(incoming)) {
		theirs := incoming[key]
		merged, err := n.update(dataPrefix+key, func(old Record) Record { return Merge(old, theirs) })
		if err != nil {
			return out, err
		}
		if merged.digest() != theirs.digest() {
			add(key, merged) // the sender is behind
		}
	}

	n.mu.Lock()
	defer n.mu.Unlock()
	set := n.shared[peer]
	if set == nil {
		return out, fmt.Errorf("%q is not a peer", peer)
	}
	ranges, send, want := set.Answer(m.Ranges[:min(len(m.Ranges), maxRanges)])
	out.Ranges, out.Want = ranges, want
	for _, key := range slices.Concat(send, m.Want) {
		if size >= maxBatch {
			break
		}
		record, err := n.load(dataPrefix + key)
		if err != nil {
			return out, err
		}
		add(key, record)
	}
	var err error
	if len(records) > 0 {
		out.Records, err = encode(records)
	}
	return out, err
}
