// Command calvin runs the deterministic database through four jobs and prints
// what each cost, in steps of simulated time and in messages: how the length
// of an epoch trades the cost of agreeing on the order against waiting for it,
// how transactions that cross partitions cost values sent and locks held, how
// a hot account makes the later transactions wait, and how a replica that lost
// everything is rebuilt by running the log again.
package main

import (
	"flag"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"strconv"

	"github.com/muratcanozdemir/data_structures/capstone/calvin"
	"github.com/muratcanozdemir/data_structures/capstone/telemetry"
)

func main() {
	defer telemetry.Report()
	n := flag.Int("n", 600, "transactions in each run")
	partitions := flag.Int("partitions", 4, "partitions in each replica")
	replicas := flag.Int("replicas", 3, "replicas")
	delay := flag.Int("delay", 3, "longest a message takes, in steps")
	seed := flag.Uint64("seed", 1, "seed for the network and the workload")
	flag.Parse()
	if err := run(*n, *partitions, *replicas, *delay, *seed, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "calvin:", err)
		os.Exit(1)
	}
}

// balance reads an account; one that was never written holds 1000.
func balance(c *calvin.Ctx, k string) int {
	v, ok := c.Get(k)
	if !ok {
		return 1000
	}
	n, _ := strconv.Atoi(string(v))
	return n
}

var procs = map[string]calvin.Proc{
	// move: Writes are the account to take from and the account to give to.
	"move": func(c *calvin.Ctx) error {
		amount, _ := strconv.Atoi(string(c.Args()))
		from, to := c.Writes()[0], c.Writes()[1]
		f, t := balance(c, from), balance(c, to)
		if f < amount {
			return fmt.Errorf("short")
		}
		c.Put(from, []byte(strconv.Itoa(f-amount)))
		c.Put(to, []byte(strconv.Itoa(t+amount)))
		return nil
	},
}

func acct(i int) string { return "a" + strconv.Itoa(i) }

func accountIndex(k string) int { n, _ := strconv.Atoi(k[1:]); return n }

// workload makes n transfers over accounts. Account i lives on partition
// i mod p. A fraction cross of them move money between two partitions, and
// hot of them touch account 0.
func workload(rng *rand.Rand, n, p int, cross, hot float64) []calvin.Txn {
	const accounts = 400
	out := make([]calvin.Txn, n)
	for i := range out {
		a := p * rng.IntN(accounts/p)
		b := p * rng.IntN(accounts/p)
		if rng.Float64() < cross && p > 1 {
			b = (b + 1 + rng.IntN(p-1)) % accounts
		}
		if rng.Float64() < hot {
			a = 0
		}
		if a == b {
			b = (b + p) % accounts
		}
		out[i] = calvin.Txn{ID: "t" + strconv.Itoa(i), Proc: "move",
			Args:   []byte("1"),
			Writes: []string{acct(a), acct(b)}}
	}
	return out
}

type outcome struct {
	mean, worst float64
	stats       calvin.Stats
	txns        int
}

// drive submits the transactions at a steady rate, and waits for all.
func drive(cfg calvin.Config, txs []calvin.Txn, perStep int) (*calvin.Cluster, outcome, error) {
	cfg.Procs = procs
	cfg.Place = func(k string, n int) int { return accountIndex(k) % n }
	c, err := calvin.New(cfg)
	if err != nil {
		return nil, outcome{}, err
	}
	before := c.Stats()
	var tickets []*calvin.Ticket
	for i, t := range txs {
		tk, err := c.Submit(i%cfg.Replicas, t)
		if err != nil {
			return nil, outcome{}, err
		}
		tickets = append(tickets, tk)
		if (i+1)%perStep == 0 {
			c.Step()
		}
	}
	if err := c.Settle(200000); err != nil {
		return nil, outcome{}, err
	}
	var o outcome
	for _, tk := range tickets {
		l := float64(tk.Latency())
		o.mean += l
		o.worst = max(o.worst, l)
	}
	o.mean /= float64(len(tickets))
	o.stats = diff(c.Stats(), before)
	o.txns = len(tickets)
	return c, o, nil
}

func diff(a, b calvin.Stats) calvin.Stats {
	return calvin.Stats{Steps: a.Steps - b.Steps, Batches: a.Batches - b.Batches, RaftMessages: a.RaftMessages - b.RaftMessages,
		RemoteReads: a.RemoteReads - b.RemoteReads, LockWaits: a.LockWaits - b.LockWaits, Restarts: a.Restarts - b.Restarts}
}

func run(n, partitions, replicas, delay int, seed uint64, out io.Writer) error {
	if n < 10 || partitions < 1 || replicas < 1 || delay < 1 {
		return fmt.Errorf("need at least 10 transactions, 1 partition, 1 replica and a delay of 1 (got %d, %d, %d, %d)", n, partitions, replicas, delay)
	}
	base := calvin.Config{Replicas: replicas, Partitions: partitions, MaxDelay: delay, Seed: seed}
	rng := func() *rand.Rand { return rand.New(rand.NewPCG(seed, 42)) }

	fmt.Fprintf(out, "epoch: %d transactions, 4 arrive each step, %d replicas, messages take 1 to %d steps\n", n, replicas, delay)
	fmt.Fprintf(out, "  %-6s %12s %14s %10s %10s\n", "epoch", "batches", "log messages", "per txn", "latency")
	fmt.Fprintf(out, "  (log messages are Raft's, heartbeats included; latency is in steps from submit to first result)\n")
	for _, e := range []int{1, 5, 20, 80} {
		cfg := base
		cfg.Epoch = e
		_, o, err := drive(cfg, workload(rng(), n, partitions, 0.3, 0), 4)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "  %-6d %12d %14d %10.2f %10.1f\n", e, o.stats.Batches, o.stats.RaftMessages, float64(o.stats.RaftMessages)/float64(o.txns), o.mean)
	}

	fmt.Fprintf(out, "cross: how many of the %d transactions touch two partitions\n", n)
	fmt.Fprintf(out, "  %-6s %14s %14s %10s %10s\n", "cross", "values sent", "per txn, all replicas", "waits", "latency")
	for _, f := range []float64{0, 0.25, 0.5, 1} {
		cfg := base
		_, o, err := drive(cfg, workload(rng(), n, partitions, f, 0), 4)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "  %-6.2f %14d %14.2f %10d %10.1f\n", f, o.stats.RemoteReads, float64(o.stats.RemoteReads)/float64(o.txns), o.stats.LockWaits, o.mean)
	}

	fmt.Fprintf(out, "hot: how many of them touch one account (all cross partitions)\n")
	fmt.Fprintf(out, "  %-6s %10s %10s %10s\n", "hot", "waits", "latency", "worst")
	for _, h := range []float64{0, 0.1, 0.5, 0.9} {
		cfg := base
		_, o, err := drive(cfg, workload(rng(), n, partitions, 1, h), 4)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "  %-6.2f %10d %10.1f %10.0f\n", h, o.stats.LockWaits, o.mean, o.worst)
	}
	return recovery(base, n, rng(), out)
}

// recovery loses a replica and rebuilds it from the log alone.
func recovery(base calvin.Config, n int, rng *rand.Rand, out io.Writer) error {
	if base.Replicas < 3 {
		fmt.Fprintf(out, "recovery: needs three replicas, skipped\n")
		return nil
	}
	base.Procs = procs
	base.Place = func(k string, n int) int { return accountIndex(k) % n }
	c, err := calvin.New(base)
	if err != nil {
		return err
	}
	txs := workload(rng, n, base.Partitions, 0.5, 0)
	for i, t := range txs[:n/2] {
		c.Submit(i%3, t)
	}
	if err := c.Settle(200000); err != nil {
		return err
	}
	c.Crash(2)
	for i, t := range txs[n/2:] {
		c.Submit(i%2, t)
	}
	if err := c.Settle(200000); err != nil {
		return err
	}
	at := c.Stats().Steps
	if err := c.Recover(2); err != nil {
		return err
	}
	if err := c.Settle(200000); err != nil {
		return err
	}
	same := c.Digest(2) == c.Digest(0)
	fmt.Fprintf(out, "recovery: replica 2 lost its data after %d transactions, and ran the log of %d again in %d steps: ", n/2, len(c.Log(2)), c.Stats().Steps-at)
	if same && c.Divergences == 0 {
		fmt.Fprintln(out, "same data as the others, same results")
	} else {
		fmt.Fprintln(out, "DIFFERENT")
		return fmt.Errorf("the recovered replica differs")
	}
	return nil
}
