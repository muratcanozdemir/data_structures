package epaxos

import (
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
)

// Config describes a cluster.
type Config struct {
	Replicas int     // odd, and at least 3
	MaxDelay int     // the longest a message takes, in steps; 1 if zero
	Loss     float64 // the chance that a message is lost
	FastWait int     // steps a leader waits for the fast path; 3 delays if zero
	Timeout  int     // steps before an unfinished instance is taken over; 8 delays if zero
	Seed     uint64

	// Faults put in on purpose, for tests.
	noFastPath    bool
	blindRecovery bool // recovery takes a proposal without looking for conflicts
}

// Stats counts what a cluster has done.
type Stats struct {
	Steps, Messages, Lost int
	Fast, Slow            int // commands their own replica committed, by path
	Recoveries            int
}

// Ticket follows one command.
type Ticket struct {
	Instance Instance
	Cmd      Command

	submitted, committedAt, finished int
	done, dropped                    bool
	read                             string
}

// Done reports whether the replica that took the command has run it.
func (t *Ticket) Done() bool { return t.done }

// Dropped reports whether the command will not be answered: its replica
// stopped, or a recovery found nobody else who had it.
func (t *Ticket) Dropped() bool { return t.dropped }

// Read is what a Get found.
func (t *Ticket) Read() string { return t.read }

// Latency is the steps from submitting the command to running it.
func (t *Ticket) Latency() int { return t.finished - t.submitted }

// CommitLatency is the steps from submitting the command to its replica
// knowing it was committed.
func (t *Ticket) CommitLatency() int { return t.committedAt - t.submitted }

type packet struct {
	due int
	m   Message
}

// Cluster is some replicas and the network between them, stepped by the caller.
type Cluster struct {
	cfg     Config
	rng     *rand.Rand
	reps    []*replica
	up      []bool
	side    []int // replicas with different numbers cannot talk
	net     []packet
	waiting []map[Instance]*Ticket
	stats   Stats

	// drop, if set, loses the messages it says yes to.
	drop func(Message) bool
}

// New returns a cluster.
func New(cfg Config) (*Cluster, error) {
	if cfg.Replicas < 3 || cfg.Replicas%2 == 0 {
		return nil, errors.New("epaxos: the number of replicas must be odd and at least 3")
	}
	if cfg.Loss < 0 || cfg.Loss >= 1 || cfg.MaxDelay < 0 || cfg.FastWait < 0 || cfg.Timeout < 0 {
		return nil, errors.New("epaxos: bad config")
	}
	cfg.MaxDelay = max(cfg.MaxDelay, 1)
	if cfg.FastWait == 0 {
		cfg.FastWait = 3 * cfg.MaxDelay
	}
	if cfg.Timeout == 0 {
		cfg.Timeout = 8 * cfg.MaxDelay
	}
	c := &Cluster{cfg: cfg, rng: rand.New(rand.NewPCG(cfg.Seed, 1)), side: make([]int, cfg.Replicas)}
	for id := range cfg.Replicas {
		c.reps = append(c.reps, newReplica(id, &c.cfg, &c.stats))
		c.up = append(c.up, true)
		c.waiting = append(c.waiting, map[Instance]*Ticket{})
	}
	return c, nil
}

// Submit gives a command to a replica, which leads it.
func (c *Cluster) Submit(replica int, cmd Command) (*Ticket, error) {
	if replica < 0 || replica >= len(c.reps) || !c.up[replica] {
		return nil, fmt.Errorf("epaxos: no replica %d to take the command", replica)
	}
	if cmd.Op < Put || cmd.Op > Get {
		return nil, fmt.Errorf("epaxos: unknown operation %d", cmd.Op)
	}
	r := c.reps[replica]
	t := &Ticket{Cmd: cmd, submitted: c.stats.Steps, committedAt: -1}
	t.Instance = r.propose(cmd)
	c.waiting[replica][t.Instance] = t
	c.flush(r)
	return t, nil
}

// Crash stops a replica. It keeps its log and loses the rest.
func (c *Cluster) Crash(id int) {
	c.up[id] = false
	for _, t := range c.waiting[id] {
		t.dropped = true
	}
	c.waiting[id] = map[Instance]*Ticket{}
	c.reps[id].restart()
}

// Recover starts a crashed replica again. It runs its log from the start.
func (c *Cluster) Recover(id int) { c.up[id] = true }

// Partition cuts the replicas named off from the others.
func (c *Cluster) Partition(ids ...int) {
	for i := range c.side {
		c.side[i] = 0
		if slices.Contains(ids, i) {
			c.side[i] = 1
		}
	}
}

// Heal joins the network again and stops losing messages.
func (c *Cluster) Heal() {
	c.Partition()
	c.cfg.Loss = 0
}

func (c *Cluster) flush(r *replica) {
	for _, m := range r.out {
		c.stats.Messages++
		if c.drop != nil && c.drop(m) || c.rng.Float64() < c.cfg.Loss {
			c.stats.Lost++
			continue
		}
		c.net = append(c.net, packet{c.stats.Steps + 1 + c.rng.IntN(c.cfg.MaxDelay), m})
	}
	r.out = r.out[:0]
}

// Step moves time on by one: messages that are due arrive, timeouts pass, and
// each replica runs what it can.
func (c *Cluster) Step() {
	c.stats.Steps++
	now := c.stats.Steps
	var due []packet
	c.net = slices.DeleteFunc(c.net, func(p packet) bool {
		if p.due <= now {
			due = append(due, p)
			return true
		}
		return false
	})
	for _, p := range due {
		m := p.m
		if !c.up[m.To] || c.side[m.From] != c.side[m.To] {
			c.stats.Lost++
			continue
		}
		c.reps[m.To].step(m)
		c.flush(c.reps[m.To])
	}
	for id, r := range c.reps {
		if !c.up[id] {
			continue
		}
		r.tick()
		// Tell the others how far each row goes, so that a replica that missed
		// a command comes to ask for it.
		if now%(2*c.cfg.Timeout) == id {
			r.broadcast(Message{Kind: Sync, Top: slices.Clone(r.top)})
		}
		c.flush(r)
		c.run(id)
	}
}

func (c *Cluster) run(id int) {
	r := c.reps[id]
	for i, t := range c.waiting[id] {
		if t.committedAt < 0 && r.isCommitted(i) {
			t.committedAt = c.stats.Steps
		}
	}
	r.execute(func(i Instance, cmd Command, read string) {
		if t := c.waiting[id][i]; t != nil {
			delete(c.waiting[id], i)
			if cmd != t.Cmd { // recovered as a no-op
				t.dropped = true
				return
			}
			t.done, t.read, t.finished = true, read, c.stats.Steps
		}
	})
}

// Quiet reports whether every replica that is up has run everything that any of
// them has heard of.
func (c *Cluster) Quiet() bool {
	top := slices.Repeat([]int{-1}, len(c.reps))
	for id, r := range c.reps {
		if c.up[id] {
			for row, s := range r.top {
				top[row] = max(top[row], s)
			}
		}
	}
	for id, r := range c.reps {
		if !c.up[id] {
			continue
		}
		for row, s := range top {
			if r.exec.done[row] <= s {
				return false
			}
		}
	}
	return true
}

// Settle steps the cluster until it is quiet.
func (c *Cluster) Settle(max int) error {
	for range max {
		c.Step()
		if c.Quiet() {
			return nil
		}
	}
	return fmt.Errorf("epaxos: not settled after %d steps", max)
}

// Stats returns what the cluster has done so far.
func (c *Cluster) Stats() Stats { return c.stats }

// Data is a replica's copy of the data.
func (c *Cluster) Data(replica int) map[string]string { return maps.Clone(c.reps[replica].exec.data) }

// Order lists the commands a replica has run on a key, oldest first.
func (c *Cluster) Order(replica int, key string) []Instance {
	return slices.Clone(c.reps[replica].exec.order[key])
}

// Check compares the replicas: no instance may be committed two ways, and two
// replicas must run the commands on a key in the same order, though one may be
// behind the other.
func (c *Cluster) Check() error {
	for row := range c.reps {
		first := map[int]Attrs{}
		for id, r := range c.reps {
			for s, rec := range r.rows[row] {
				if rec.status != Committed {
					continue
				}
				if a, ok := first[s]; !ok {
					first[s] = rec.attrs
				} else if !a.equal(rec.attrs) {
					return fmt.Errorf("epaxos: instance %d.%d is committed as %+v and, at replica %d, as %+v", row, s, a, id, rec.attrs)
				}
			}
		}
	}
	longest := map[string][]Instance{}
	for id, r := range c.reps {
		for _, key := range slices.Sorted(maps.Keys(r.exec.order)) {
			mine, best := r.exec.order[key], longest[key]
			n := min(len(mine), len(best))
			if !slices.Equal(mine[:n], best[:n]) {
				return fmt.Errorf("epaxos: replica %d ran the commands on %q as %v, another as %v", id, key, mine, best)
			}
			if len(mine) > len(best) {
				longest[key] = mine
			}
		}
	}
	return nil
}
