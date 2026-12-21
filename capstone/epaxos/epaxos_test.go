package epaxos

import (
	"fmt"
	"maps"
	"math/rand/v2"
	"testing"
)

func newCluster(t *testing.T, cfg Config) *Cluster {
	t.Helper()
	c, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// chaos runs random commands while replicas crash, the network splits and
// messages are lost, then heals everything and checks the replicas.
func chaos(seed uint64, n, commands, keys int, blind bool) error {
	rng := rand.New(rand.NewPCG(seed, 2))
	c, err := New(Config{Replicas: n, MaxDelay: 1 + rng.IntN(6), Loss: rng.Float64() * 0.25,
		Timeout: 10 + rng.IntN(30), Seed: seed, blindRecovery: blind})
	if err != nil {
		return err
	}
	f := (n - 1) / 2
	down := map[int]bool{}
	var tickets []*Ticket
	after := map[*Ticket][]*Ticket{} // finished before it was submitted, on its key
	for step := 0; len(tickets) < commands && step < 100000; step++ {
		if rng.IntN(3) == 0 {
			to := rng.IntN(n)
			if !down[to] {
				cmd := Command{Op: Append, Key: fmt.Sprint("k", rng.IntN(keys)), Value: fmt.Sprint(len(tickets), ",")}
				if rng.IntN(4) == 0 {
					cmd.Op, cmd.Value = Get, ""
				}
				var before []*Ticket
				for _, t := range tickets {
					if t.done && t.Cmd.Key == cmd.Key {
						before = append(before, t)
					}
				}
				t, err := c.Submit(to, cmd)
				if err != nil {
					return err
				}
				tickets, after[t] = append(tickets, t), before
			}
		}
		switch x := rng.IntN(200); {
		case x < 4 && len(down) < f:
			id := rng.IntN(n)
			down[id] = true
			c.Crash(id)
		case x < 10:
			for id := range n {
				if down[id] {
					delete(down, id)
					c.Recover(id)
					break
				}
			}
		case x == 10:
			c.Partition(rng.Perm(n)[:f]...)
		case x < 14:
			c.Partition()
		}
		c.Step()
		if err := c.Check(); err != nil {
			return err
		}
	}
	c.Heal()
	for id := range down {
		c.Recover(id)
	}
	if err := c.Settle(20000); err != nil {
		return err
	}
	if err := c.Check(); err != nil {
		return err
	}
	for id := 1; id < n; id++ {
		if !maps.Equal(c.Data(0), c.Data(id)) {
			return fmt.Errorf("replica %d differs from replica 0", id)
		}
	}
	// A command that was finished before another was submitted runs first.
	for _, t := range tickets {
		if !t.done {
			continue
		}
		position := map[Instance]int{}
		for at, i := range c.Order(0, t.Cmd.Key) {
			position[i] = at
		}
		for _, b := range after[t] {
			if position[b.Instance] >= position[t.Instance] {
				return fmt.Errorf("%v finished before %v was sent, and ran after it", b.Instance, t.Instance)
			}
		}
	}
	return nil
}

func TestRandomFaults(t *testing.T) {
	seeds := 10
	if testing.Short() {
		seeds = 4
	}
	for _, n := range []int{3, 5, 7} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			t.Parallel()
			for seed := range seeds {
				if err := chaos(uint64(seed), n, 60, 1+seed%3, false); err != nil {
					t.Fatalf("seed %d: %v", seed, err)
				}
			}
		})
	}
}

func TestFastAndSlowPath(t *testing.T) {
	for _, n := range []int{3, 5} {
		c := newCluster(t, Config{Replicas: n})
		a, _ := c.Submit(0, Command{Op: Put, Key: "x", Value: "1"})
		b, _ := c.Submit(1, Command{Op: Put, Key: "y", Value: "2"})
		if err := c.Settle(100); err != nil {
			t.Fatal(err)
		}
		if a.CommitLatency() != 2 || b.CommitLatency() != 2 {
			t.Errorf("n=%d: commands that do not interfere took %d and %d steps, not one round trip", n, a.CommitLatency(), b.CommitLatency())
		}
		// Two at once on one key: at least one needs the second round.
		a, _ = c.Submit(0, Command{Op: Append, Key: "x", Value: "a"})
		b, _ = c.Submit(n-1, Command{Op: Append, Key: "x", Value: "b"})
		if err := c.Settle(100); err != nil {
			t.Fatal(err)
		}
		if max(a.CommitLatency(), b.CommitLatency()) != 4 {
			t.Errorf("n=%d: interfering commands took %d and %d steps", n, a.CommitLatency(), b.CommitLatency())
		}
		g, _ := c.Submit(1, Command{Op: Get, Key: "x"})
		if err := c.Settle(100); err != nil {
			t.Fatal(err)
		}
		if !g.Done() || g.Read() != c.Data(0)["x"] || g.Latency() < 2 {
			t.Errorf("n=%d: read %q, data %q", n, g.Read(), c.Data(0)["x"])
		}
		if err := c.Check(); err != nil {
			t.Fatal(err)
		}
	}
}

// The leader commits on the fast path and stops before anyone hears of it: the
// others must arrive at the same answer.
func TestRecoverFastCommit(t *testing.T) {
	for _, n := range []int{3, 5, 7} {
		c := newCluster(t, Config{Replicas: n})
		c.drop = func(m Message) bool { return m.Kind == Commit && m.From == 0 }
		tk, _ := c.Submit(0, Command{Op: Put, Key: "x", Value: "1"})
		c.Step()
		c.Step()
		if !tk.Done() {
			t.Fatalf("n=%d: not committed in one round trip", n)
		}
		c.Crash(0)
		c.drop = nil
		if err := c.Settle(2000); err != nil {
			t.Fatal(err)
		}
		if err := c.Check(); err != nil {
			t.Fatal(err)
		}
		if got := c.Data(1)["x"]; got != "1" {
			t.Errorf("n=%d: the committed write was lost: %q", n, got)
		}
	}
}

// A leader that stops with its command half told: either the command survives
// or the slot becomes a no-op, and the replicas agree which.
func TestRecoverUnfinished(t *testing.T) {
	for _, n := range []int{3, 5} {
		for told := range n {
			c := newCluster(t, Config{Replicas: n})
			c.drop = func(m Message) bool { return m.From == 0 && m.To > told }
			c.Submit(0, Command{Op: Put, Key: "x", Value: "1"})
			c.Step()
			c.Crash(0)
			c.drop = nil
			// A later command makes replicas that know of the slot wait for it.
			later, _ := c.Submit(n-1, Command{Op: Append, Key: "x", Value: "2"})
			if err := c.Settle(2000); err != nil {
				t.Fatalf("n=%d told=%d: %v", n, told, err)
			}
			if err := c.Check(); err != nil {
				t.Fatal(err)
			}
			// The unfinished write may be ordered before the later one, after it,
			// or, if too few heard of it, dropped or not yet known.
			got := c.Data(1)["x"]
			if !later.Done() || got != "1" && got != "2" && got != "12" || told == 0 && got != "2" || told == n-1 && got != "12" {
				t.Errorf("n=%d told=%d: x is %q", n, told, got)
			}
			c.Recover(0)
			if err := c.Settle(2000); err != nil {
				t.Fatal(err)
			}
			if err := c.Check(); err != nil {
				t.Fatal(err)
			}
			if c.Data(0)["x"] != c.Data(1)["x"] {
				t.Errorf("n=%d told=%d: the returning replica has %q, not %q", n, told, c.Data(0)["x"], c.Data(1)["x"])
			}
		}
	}
}

// Without the fast path the protocol is still correct, only slower.
func TestSlowPathOnly(t *testing.T) {
	c := newCluster(t, Config{Replicas: 5, noFastPath: true})
	tk, _ := c.Submit(0, Command{Op: Put, Key: "x", Value: "1"})
	if err := c.Settle(100); err != nil {
		t.Fatal(err)
	}
	if tk.CommitLatency() != 4 {
		t.Errorf("took %d steps", tk.CommitLatency())
	}
}

// The checks must be able to fail: a recovery that takes a proposal without
// looking for conflicting commands breaks agreement on some schedule.
func TestChecksCatchBlindRecovery(t *testing.T) {
	for seed := 230; seed < 3000; seed++ {
		if err := chaos(uint64(seed), 3+2*(seed%2), 40, 1, true); err != nil {
			t.Logf("seed %d: %v", seed, err)
			return
		}
	}
	t.Error("no schedule showed the fault")
}

func TestBadInput(t *testing.T) {
	for _, cfg := range []Config{{Replicas: 1}, {Replicas: 4}, {Replicas: 3, Loss: 1}, {Replicas: 3, MaxDelay: -1}} {
		if _, err := New(cfg); err == nil {
			t.Errorf("%+v was accepted", cfg)
		}
	}
	c := newCluster(t, Config{Replicas: 3})
	c.Crash(1)
	for _, id := range []int{-1, 1, 3} {
		if _, err := c.Submit(id, Command{Op: Put, Key: "x"}); err == nil {
			t.Errorf("replica %d took a command", id)
		}
	}
	if _, err := c.Submit(0, Command{}); err == nil {
		t.Error("a no-op was accepted")
	}
}
