package calvin

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strconv"

	"github.com/muratcanozdemir/data_structures/capstone/gobs"
	"github.com/muratcanozdemir/data_structures/capstone/raft"
)

// Config describes a cluster. Zero values select the defaults.
type Config struct {
	Replicas   int // default 3
	Partitions int // default 3
	Procs      map[string]Proc
	// Epoch is how many steps a sequencer collects transactions before it puts
	// them in the log as one batch. Default 5.
	Epoch int
	// MaxDelay is the longest a message takes: each takes between one step and
	// this many, so messages overtake each other. Default 3.
	MaxDelay int
	// Drop is the chance that a message of the log's Raft group is lost.
	Drop float64
	Seed uint64
	// Place says which partition holds a key, from 0 to n-1. Default: a hash.
	Place func(key string, n int) int
}

// Stats counts what a cluster did.
type Stats struct {
	Steps        int
	Batches      int // put in the log, with those proposed again
	RaftMessages int
	RemoteReads  int // read values sent from one partition to another
	LockWaits    int // transactions that waited for a lock at a partition
	Restarts     int
}

// Cluster is every replica of a database, and the network between them.
// It is not safe for concurrent use.
type Cluster struct {
	cfg     Config
	rng     *rand.Rand
	now     int
	reps    []*replica
	net     []packet
	seq     uint64
	tickets map[string]*Ticket
	// Divergences counts results that one replica reported differently from
	// another. Determinism says it is always zero.
	Divergences int
	stats       Stats
	// unsafeReverse makes odd replicas take each batch in the other order, for
	// the test that shows replicas then differ. Nothing else sets it.
	unsafeReverse bool
}

type replica struct {
	c    *Cluster
	id   int
	up   bool
	inc  int // changes each time the replica restarts, so that old messages are dropped
	name string

	store *raft.MemoryStorage // the log's disk: it survives a crash
	node  *raft.Node

	buf      []Txn
	nbatch   uint64
	inflight map[uint64]*inflight

	parts []*partition
	seen  map[string]bool // transactions already in the order
	log   []Txn           // the order
}

type inflight struct {
	batch batch
	sent  int
}

type batch struct {
	Seq  int
	N    uint64
	Txns []Txn
}

type readMsg struct {
	Ord      uint64
	From, To int
	Values   map[string]*[]byte
}

type packet struct {
	at    int
	seq   uint64
	to    int
	inc   int
	raft  *raft.Message
	batch *batch
	read  *readMsg
}

// Ticket is a client's claim on the result of a transaction.
type Ticket struct {
	ID                  string
	done                bool
	result              Result
	submitted, finished int
}

// Latency is the steps from the submission to the first replica finishing the
// transaction, once it is done.
func (t *Ticket) Latency() int { return t.finished - t.submitted }

// Done says whether the transaction has finished somewhere.
func (t *Ticket) Done() bool { return t.done }

// Result is what the transaction came to, once it is done.
func (t *Ticket) Result() Result { return t.result }

// New makes a cluster and runs it until the log has a leader.
func New(cfg Config) (*Cluster, error) {
	if cfg.Replicas == 0 {
		cfg.Replicas = 3
	}
	if cfg.Partitions == 0 {
		cfg.Partitions = 3
	}
	if cfg.Epoch == 0 {
		cfg.Epoch = 5
	}
	if cfg.MaxDelay == 0 {
		cfg.MaxDelay = 3
	}
	if cfg.Replicas < 1 || cfg.Partitions < 1 || cfg.Epoch < 1 || cfg.MaxDelay < 1 || cfg.Drop < 0 || cfg.Drop >= 1 {
		return nil, fmt.Errorf("calvin: bad configuration %+v", cfg)
	}
	c := &Cluster{cfg: cfg, rng: rand.New(rand.NewPCG(cfg.Seed, 0x6a09e667)), tickets: map[string]*Ticket{}}
	for i := 0; i < cfg.Replicas; i++ {
		r := &replica{c: c, id: i, name: "r" + strconv.Itoa(i), store: &raft.MemoryStorage{}}
		c.reps = append(c.reps, r)
		if err := r.start(); err != nil {
			return nil, err
		}
	}
	for i := 0; i < 2000 && c.Leader() < 0; i++ {
		c.Step()
	}
	if c.Leader() < 0 {
		return nil, errors.New("calvin: no leader was elected")
	}
	return c, nil
}

func (c *Cluster) place(key string, n int) int {
	if c.cfg.Place != nil {
		return c.cfg.Place(key, n) % n
	}
	return owner(key, n)
}

// start brings a replica up with nothing in memory but what its log holds.
func (r *replica) start() error {
	var peers []string
	for j := 0; j < r.c.cfg.Replicas; j++ {
		if j != r.id {
			peers = append(peers, "r"+strconv.Itoa(j))
		}
	}
	d := r.c.cfg.MaxDelay
	node, err := raft.New(raft.Config{ID: r.name, Peers: peers, Storage: r.store,
		ElectionTicks: max(10, 6*d), HeartbeatTicks: max(2, d),
		Rand: rand.New(rand.NewPCG(r.c.cfg.Seed, uint64(r.id)+uint64(r.inc)<<32))})
	if err != nil {
		return err
	}
	r.node, r.up = node, true
	r.inc++
	r.buf, r.inflight, r.seen, r.log = nil, map[uint64]*inflight{}, map[string]bool{}, nil
	r.parts = nil
	for i := 0; i < r.c.cfg.Partitions; i++ {
		r.parts = append(r.parts, newPartition(r, i))
	}
	return nil
}

// Crash stops a replica and loses everything in its memory: the transactions
// it had not put in the log, and all of its data. Its copy of the log stays.
func (c *Cluster) Crash(i int) {
	r := c.reps[i]
	r.up, r.node, r.parts, r.buf, r.inflight = false, nil, nil, nil, nil
}

// Recover restarts a crashed replica. It has no data: it takes the log from
// the others and runs every transaction in it again, which, as the order is
// the same and the procedures are deterministic, brings it to the state of the
// others.
func (c *Cluster) Recover(i int) error {
	if c.reps[i].up {
		return nil
	}
	return c.reps[i].start()
}

// Up says whether a replica is running.
func (c *Cluster) Up(i int) bool { return c.reps[i].up }

// Leader returns the replica that leads the log, or -1.
func (c *Cluster) Leader() int {
	for _, r := range c.reps {
		if r.up && r.node.Role() == raft.Leader {
			return r.id
		}
	}
	return -1
}

// Stats returns the counts so far.
func (c *Cluster) Stats() Stats { return c.stats }

func (c *Cluster) send(p packet) {
	c.seq++
	p.seq = c.seq
	p.at = c.now + 1 + c.rng.IntN(c.cfg.MaxDelay)
	c.net = append(c.net, p)
}

// Submit gives a transaction to the sequencer of a replica. A transaction
// whose ID is already known is not run again; the ticket of the first comes
// back, so a client may submit again, to any replica, and be sure it ran once.
func (c *Cluster) Submit(replica int, t Txn) (*Ticket, error) {
	r := c.reps[replica]
	if !r.up {
		return nil, fmt.Errorf("calvin: replica %d is down", replica)
	}
	if t.ID == "" {
		return nil, errors.New("calvin: a transaction needs an ID")
	}
	tk := c.tickets[t.ID]
	if tk == nil {
		tk = &Ticket{ID: t.ID, submitted: c.now}
		c.tickets[t.ID] = tk
	}
	if !tk.done {
		// The caller may use its slices again.
		t.Args, t.Reads, t.Writes = slices.Clone(t.Args), slices.Clone(t.Reads), slices.Clone(t.Writes)
		r.buf = append(r.buf, t)
	}
	return tk, nil
}

// Step runs the whole cluster for one step of time.
func (c *Cluster) Step() {
	c.now++
	c.stats.Steps++
	var due []packet
	rest := c.net[:0]
	for _, p := range c.net {
		if p.at <= c.now {
			due = append(due, p)
		} else {
			rest = append(rest, p)
		}
	}
	c.net = rest
	slices.SortFunc(due, func(a, b packet) int { return int(a.seq) - int(b.seq) })
	for _, p := range due {
		c.deliver(p)
	}
	for _, r := range c.reps {
		if r.up {
			r.step()
		}
	}
}

func (c *Cluster) deliver(p packet) {
	r := c.reps[p.to]
	if !r.up {
		return
	}
	switch {
	case p.raft != nil:
		r.node.Step(*p.raft)
	case p.batch != nil:
		r.propose(*p.batch)
	case p.read != nil:
		if p.inc == r.inc {
			r.parts[p.read.To].onRead(p.read)
		}
	}
}

func (r *replica) step() {
	c := r.c
	r.node.Tick()
	if c.now%c.cfg.Epoch == 0 {
		if len(r.buf) > 0 {
			r.nbatch++
			b := &inflight{batch: batch{Seq: r.id, N: r.nbatch, Txns: r.buf}, sent: c.now}
			r.buf = nil
			r.inflight[b.batch.N] = b
			batches.Inc()
			c.stats.Batches++
			r.forward(b.batch)
		}
		for _, b := range r.inflight { // not in the log yet: the proposal may have been lost
			if c.now-b.sent >= 8*c.cfg.Epoch+6*c.cfg.MaxDelay {
				b.sent = c.now
				c.stats.Batches++
				r.forward(b.batch)
			}
		}
	}
	for _, m := range r.node.Messages() {
		if c.cfg.Drop > 0 && c.rng.Float64() < c.cfg.Drop {
			continue
		}
		m := m
		c.stats.RaftMessages++
		c.send(packet{to: c.byName(m.To), raft: &m})
	}
	_, entries := r.node.Committed()
	for _, e := range entries {
		if len(e.Command) == 0 {
			continue
		}
		var b batch
		if err := gobs.Decode(e.Command, &b); err != nil {
			continue
		}
		r.apply(b)
	}
}

func (c *Cluster) byName(name string) int {
	i, _ := strconv.Atoi(name[1:])
	return i
}

// forward hands a batch to the leader of the log.
func (r *replica) forward(b batch) {
	if r.node.Role() == raft.Leader {
		r.propose(b)
	} else if l := r.node.Leader(); l != "" {
		r.c.send(packet{to: r.c.byName(l), batch: &b})
	}
}

func (r *replica) propose(b batch) {
	data, err := gobs.Encode(b)
	if err == nil {
		r.node.Propose(data)
	}
}

// ANCHOR: apply
// apply takes a batch from the log and gives its transactions, in order, to
// every partition. This is the whole of the agreement: nothing else decides
// what order the transactions run in.
func (r *replica) apply(b batch) {
	if b.Seq == r.id {
		delete(r.inflight, b.N)
	}
	txs := b.Txns
	if r.c.unsafeReverse && r.id%2 == 1 {
		txs = slices.Clone(txs)
		slices.Reverse(txs)
	}
	for _, t := range txs {
		if r.seen[t.ID] {
			continue
		}
		r.seen[t.ID] = true
		ord := uint64(len(r.log))
		r.log = append(r.log, t)
		for _, p := range r.parts {
			p.admit(ord, t)
		}
	}
}

// ANCHOR_END: apply

func (c *Cluster) report(id string, res Result, from int) {
	tk := c.tickets[id]
	if tk == nil {
		return
	}
	if !tk.done {
		tk.done, tk.result, tk.finished = true, res, c.now
		return
	}
	if tk.result.Committed != res.Committed || tk.result.Err != res.Err || string(tk.result.Value) != string(res.Value) {
		c.Divergences++
	}
}

// Quiet says whether everything submitted to a running replica has finished,
// and all running replicas have run the same transactions.
func (c *Cluster) Quiet() bool {
	var want uint64
	first := true
	for _, r := range c.reps {
		if !r.up {
			continue
		}
		if len(r.buf) > 0 || len(r.inflight) > 0 {
			return false
		}
		for _, p := range r.parts {
			if len(p.live) > 0 {
				return false
			}
		}
		if first {
			want, first = uint64(len(r.log)), false
		} else if uint64(len(r.log)) != want {
			return false
		}
	}
	for _, p := range c.net {
		if p.read != nil {
			return false
		}
	}
	return true
}

// Settle steps the cluster until it is quiet, or fails after max steps.
func (c *Cluster) Settle(max int) error {
	for range max {
		if c.Quiet() {
			return nil
		}
		c.Step()
	}
	return fmt.Errorf("calvin: not quiet after %d steps", max)
}

// Wait steps the cluster until the ticket's transaction has finished.
func (c *Cluster) Wait(t *Ticket, max int) (Result, error) {
	for i := 0; i < max && !t.done; i++ {
		c.Step()
	}
	if !t.done {
		return Result{}, fmt.Errorf("calvin: %s unfinished after %d steps", t.ID, max)
	}
	return t.result, nil
}

// Get reads a key as a replica has it now, with no lock and no order. It is
// for looking, and for planning.
func (c *Cluster) Get(replica int, key string) ([]byte, bool) {
	r := c.reps[replica]
	if !r.up {
		return nil, false
	}
	v, ok := r.parts[c.place(key, len(r.parts))].data[key]
	return slices.Clone(v), ok
}

// Log returns the transactions a replica has taken from the log, in order.
func (c *Cluster) Log(replica int) []Txn { return slices.Clone(c.reps[replica].log) }

// Data returns every key and value of a running replica.
func (c *Cluster) Data(replica int) map[string][]byte {
	out := map[string][]byte{}
	for _, p := range c.reps[replica].parts {
		for k, v := range p.data {
			out[k] = slices.Clone(v)
		}
	}
	return out
}

// Digest is a hash of a replica's data, equal for two replicas that hold the
// same keys and values.
func (c *Cluster) Digest(replica int) [32]byte { return Digest(c.Data(replica)) }

// Digest hashes a map of keys and values.
func Digest(data map[string][]byte) [32]byte {
	keys := make([]string, 0, len(data))
	for k := range data {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	h := sha256.New()
	for _, k := range keys {
		fmt.Fprintf(h, "%d:%s=%d:", len(k), k, len(data[k]))
		h.Write(data[k])
	}
	var out [32]byte
	copy(out[:], h.Sum(nil))
	return out
}

// Serial runs transactions one after another on a single map, in the order
// given, and returns what is left. It is what every replica must be
// equivalent to.
func Serial(procs map[string]Proc, order []Txn) map[string][]byte {
	data := map[string][]byte{}
	for _, t := range order {
		values := map[string]*[]byte{}
		for _, k := range append(slices.Clone(t.Reads), t.Writes...) {
			if v, ok := data[k]; ok {
				values[k] = &v
			} else {
				values[k] = nil
			}
		}
		res, writes := run(procs[t.Proc], &t, values)
		if !res.Committed {
			continue
		}
		for k, w := range writes {
			if w.del {
				delete(data, k)
			} else {
				data[k] = w.val
			}
		}
	}
	return data
}

// Plan makes a transaction whose keys depend on what is in the database: it
// reads through the function it is given, and returns the transaction with the
// keys, and the arguments that say what it assumed. The procedure must check
// its assumption under its locks, and return ErrRestart if it does not hold.
type Plan func(read func(key string) ([]byte, bool)) Txn

// Planned runs a transaction made by plan, again and again from a new plan
// while the procedure finds the plan out of date, up to tries times. It
// returns the result and the number of plans it took.
func (c *Cluster) Planned(replica int, id, proc string, plan Plan, tries, steps int) (Result, int, error) {
	for n := 1; n <= tries; n++ {
		t := plan(func(k string) ([]byte, bool) { return c.Get(replica, k) })
		t.ID, t.Proc = id+"#"+strconv.Itoa(n), proc
		tk, err := c.Submit(replica, t)
		if err != nil {
			return Result{}, n, err
		}
		res, err := c.Wait(tk, steps)
		if err != nil {
			return res, n, err
		}
		if !res.Restart {
			return res, n, nil
		}
		restarts.Inc()
		c.stats.Restarts++
	}
	return Result{}, tries, fmt.Errorf("calvin: %s still out of date after %d plans", id, tries)
}
