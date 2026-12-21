// Command epaxos runs Egalitarian Paxos, a consensus protocol with no leader,
// through three jobs and prints what each cost: how often commands are
// committed in one round trip as more of them touch the same key, what larger
// clusters ask of a fast quorum, and what happens to the commands of replicas
// that stop.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"strconv"

	"github.com/muratcanozdemir/data_structures/capstone/epaxos"
	"github.com/muratcanozdemir/data_structures/capstone/telemetry"
)

func main() {
	defer telemetry.Report()
	n := flag.Int("n", 600, "commands in each run")
	delay := flag.Int("delay", 3, "longest a message takes, in steps")
	seed := flag.Uint64("seed", 1, "seed for the network and the workload")
	flag.Parse()
	if err := run(*n, *delay, *seed, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "epaxos:", err)
		os.Exit(1)
	}
}

type result struct {
	stats             epaxos.Stats
	answered, dropped int
	latency           float64 // mean steps to commit
}

// load sends one command in each step, to each replica in turn, of which the
// given share are for one key and the rest for keys of their own. Halfway, the
// replicas in crash stop for good.
func load(n, replicas, delay int, hot float64, seed uint64, crash []int) (result, error) {
	var res result
	c, err := epaxos.New(epaxos.Config{Replicas: replicas, MaxDelay: delay, Seed: seed})
	if err != nil {
		return res, err
	}
	rng := rand.New(rand.NewPCG(seed, 3))
	down := map[int]bool{}
	var tickets []*epaxos.Ticket
	for i := range n {
		if i == n/2 {
			for _, id := range crash {
				c.Crash(id)
				down[id] = true
			}
		}
		to := i % replicas
		for down[to] {
			to = (to + 1) % replicas
		}
		key := "k" + strconv.Itoa(i)
		if rng.Float64() < hot {
			key = "hot"
		}
		t, err := c.Submit(to, epaxos.Command{Op: epaxos.Append, Key: key, Value: "."})
		if err != nil {
			return res, err
		}
		tickets = append(tickets, t)
		c.Step()
	}
	if err := c.Settle(100 * n); err != nil {
		return res, err
	}
	if err := c.Check(); err != nil {
		return res, err
	}
	total := 0
	for _, t := range tickets {
		if t.Done() {
			res.answered++
			total += t.CommitLatency()
		} else {
			res.dropped++
		}
	}
	res.stats = c.Stats()
	res.latency = float64(total) / float64(max(res.answered, 1))
	return res, nil
}

func run(n, delay int, seed uint64, w io.Writer) error {
	if n < 10 || delay < 1 {
		return errors.New("need at least 10 commands and a delay of at least 1")
	}
	fmt.Fprintf(w, "conflicts: 5 replicas, %d commands, one a step, messages take up to %d steps\n", n, delay)
	fmt.Fprintf(w, "  %-12s %10s %18s %18s\n", "on one key", "one round", "steps to commit", "messages/command")
	for _, hot := range []float64{0, 0.02, 0.1, 0.5, 1} {
		r, err := load(n, 5, delay, hot, seed, nil)
		if err != nil {
			return err
		}
		fmt.Fprintf(w, "  %11.0f%% %9.0f%% %18.1f %18.1f\n", 100*hot,
			100*float64(r.stats.Fast)/float64(n), r.latency, float64(r.stats.Messages)/float64(n))
	}
	fmt.Fprintln(w, "size: no conflicts")
	for _, replicas := range []int{3, 5, 7} {
		r, err := load(n, replicas, delay, 0, seed, nil)
		if err != nil {
			return err
		}
		f := (replicas - 1) / 2
		fmt.Fprintf(w, "  %d replicas: %d may stop, a fast quorum is %d, %.1f steps to commit\n",
			replicas, f, f+(f+1)/2, r.latency)
	}
	fmt.Fprintln(w, "stop: 5 replicas, 10% on one key, replicas stop halfway and do not return")
	for _, crash := range [][]int{{4}, {3, 4}} {
		r, err := load(n, 5, delay, 0.1, seed, crash)
		if err != nil {
			return err
		}
		fmt.Fprintf(w, "  %d stopped: %d answered, %d unanswered, %d recoveries, %.0f%% of commits in one round, replicas agree\n",
			len(crash), r.answered, r.dropped, r.stats.Recoveries,
			100*float64(r.stats.Fast)/float64(max(r.stats.Fast+r.stats.Slow, 1)))
	}
	return nil
}
