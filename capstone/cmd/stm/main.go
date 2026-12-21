// Command stm runs two jobs on transactional memory and prints what happened.
// A bank, whose workers move money between accounts while an auditor keeps
// adding up all the accounts in one transaction: the total never wavers. And
// a pipeline, whose consumers take from whichever of two small queues has
// something, and sleep when neither has. The counts are of events, not times,
// so a busy machine changes them a little and not their meaning.
package main

import (
	"flag"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"sync"
	"sync/atomic"

	"github.com/muratcanozdemir/data_structures/capstone/stm"
	"github.com/muratcanozdemir/data_structures/capstone/telemetry"
)

func main() {
	defer telemetry.Report()
	accounts := flag.Int("accounts", 8, "accounts in the bank")
	workers := flag.Int("workers", 4, "goroutines moving money, and producing items")
	n := flag.Int("n", 2000, "transfers by each worker, and items made by each producer")
	seed := flag.Uint64("seed", 1, "seed for the choice of accounts and amounts")
	flag.Parse()
	if err := run(*accounts, *workers, *n, *seed, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "stm:", err)
		os.Exit(1)
	}
}

func run(accounts, workers, n int, seed uint64, out io.Writer) error {
	if accounts < 2 || workers < 1 || n < 1 {
		return fmt.Errorf("need at least 2 accounts, 1 worker and 1 item (got %d, %d, %d)", accounts, workers, n)
	}
	if err := bank(accounts, workers, n, seed, out); err != nil {
		return err
	}
	return pipeline(workers, n, out)
}

const opening = 100

func bank(accounts, workers, n int, seed uint64, out io.Writer) error {
	before := stm.Counts()
	acc := make([]*stm.Var[int], accounts)
	for i := range acc {
		acc[i] = stm.NewVar(opening)
	}
	total := func(tx *stm.Tx) int {
		sum := 0
		for _, a := range acc {
			sum += a.Load(tx)
		}
		return sum
	}
	var stop atomic.Bool
	var audits, wrong atomic.Int64
	var auditor sync.WaitGroup
	auditor.Add(1)
	go func() {
		defer auditor.Done()
		for !stop.Load() {
			if stm.Atomically(total) != accounts*opening {
				wrong.Add(1)
			}
			audits.Add(1)
		}
	}()
	var moved, refused atomic.Int64
	var wg sync.WaitGroup
	for w := range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rng := rand.New(rand.NewPCG(seed, uint64(w)))
			for range n {
				from, to := rng.IntN(accounts), rng.IntN(accounts)
				if from == to {
					continue
				}
				amount := 1 + rng.IntN(opening/2)
				ok := stm.Atomically(func(tx *stm.Tx) bool {
					f := acc[from].Load(tx)
					if f < amount {
						return false
					}
					acc[from].Store(tx, f-amount)
					acc[to].Store(tx, acc[to].Load(tx)+amount)
					return true
				})
				if ok {
					moved.Add(1)
				} else {
					refused.Add(1)
				}
			}
		}()
	}
	wg.Wait()
	stop.Store(true)
	auditor.Wait()
	end := stm.Atomically(total)
	s := stm.Counts()
	fmt.Fprintf(out, "bank: %d accounts, %d workers: %d transfers made, %d refused for lack of funds\n", accounts, workers, moved.Load(), refused.Load())
	fmt.Fprintf(out, "  total %d at the end, from %d at the start; %d audits ran beside the transfers, %d saw another total\n", end, accounts*opening, audits.Load(), wrong.Load())
	fmt.Fprintf(out, "  %d writing commits; attempts thrown away: %d at a read, %d at the locks, %d at the check\n",
		s.Commits-before.Commits, s.ReadConflicts-before.ReadConflicts, s.LockConflicts-before.LockConflicts, s.Invalid-before.Invalid)
	if end != accounts*opening || wrong.Load() != 0 {
		return fmt.Errorf("money was made or lost")
	}
	return nil
}

func pipeline(producers, n int, out io.Writer) error {
	before := stm.Counts()
	qs := [2]*stm.Queue[int]{stm.NewQueue[int](4), stm.NewQueue[int](4)}
	consumers := max(1, producers/2)
	var wg, cw sync.WaitGroup
	var sum, taken atomic.Int64
	for p := range producers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range n {
				item := p*n + i
				stm.Do(func(tx *stm.Tx) { qs[p%2].Put(tx, item) }) // each producer has one queue, which fills and makes it wait
			}
		}()
	}
	for range consumers {
		cw.Add(1)
		go func() {
			defer cw.Done()
			for {
				item := stm.Atomically(func(tx *stm.Tx) int { return stm.OrElse(tx, qs[0].Take, qs[1].Take) })
				if item < 0 {
					return
				}
				sum.Add(int64(item))
				taken.Add(1)
			}
		}()
	}
	wg.Wait()
	for int(taken.Load()) < producers*n {
		stm.Do(func(tx *stm.Tx) { // wait for the queues to drain, by the same means
			if qs[0].Len(tx)+qs[1].Len(tx) > 0 {
				stm.Retry(tx)
			}
		})
	}
	for range consumers {
		stm.Do(func(tx *stm.Tx) { qs[0].Put(tx, -1) })
	}
	cw.Wait()
	s := stm.Counts()
	want := int64(producers*n) * int64(producers*n-1) / 2
	fmt.Fprintf(out, "pipeline: %d producers, %d consumers, two queues of 4: %d items taken, sum %d (should be %d)\n", producers, consumers, taken.Load(), sum.Load(), want)
	fmt.Fprintf(out, "  %d sleeps on Retry, and %d Retry calls that found at once that something had changed\n", s.Slept-before.Slept, s.Woken-before.Woken)
	if sum.Load() != want {
		return fmt.Errorf("items were lost or repeated")
	}
	return nil
}
