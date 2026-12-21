package calvin

import (
	"fmt"
	"math/rand/v2"
	"reflect"
	"strconv"
	"testing"
)

// Bank procedures. Accounts hold decimal strings.
func balance(c *Ctx, k string) int {
	v, _ := c.Get(k)
	n, _ := strconv.Atoi(string(v))
	return n
}

func put(c *Ctx, k string, n int) { c.Put(k, []byte(strconv.Itoa(n))) }

var procs = map[string]Proc{
	// transfer: args "amount"; Writes = [from, to]; aborts if from is short.
	"transfer": func(c *Ctx) error {
		amount, _ := strconv.Atoi(string(c.Args()))
		from, to := c.txn.Writes[0], c.txn.Writes[1]
		if balance(c, from) < amount {
			return fmt.Errorf("insufficient funds in %s", from)
		}
		put(c, from, balance(c, from)-amount)
		put(c, to, balance(c, to)+amount)
		return nil
	},
	"deposit": func(c *Ctx) error {
		put(c, c.txn.Writes[0], balance(c, c.txn.Writes[0])+1000)
		return nil
	},
	// total: Reads = accounts; returns their sum.
	"total": func(c *Ctx) error {
		sum := 0
		for _, k := range c.txn.Reads {
			sum += balance(c, k)
		}
		c.Return([]byte(strconv.Itoa(sum)))
		return nil
	},
	"snoop": func(c *Ctx) error { c.Get("not declared"); return nil },
	"boom":  func(c *Ctx) error { panic("boom") },
	"half": func(c *Ctx) error { // writes, then aborts: nothing may stay
		c.Put(c.txn.Writes[0], []byte("half"))
		return fmt.Errorf("changed my mind")
	},
	"pair": func(c *Ctx) error {
		c.Put(c.txn.Writes[0], []byte("x"))
		c.Delete(c.txn.Writes[0])
		if _, ok := c.Get(c.txn.Writes[0]); ok {
			return fmt.Errorf("saw a deleted key")
		}
		c.Put(c.txn.Writes[1], []byte("y"))
		return nil
	},
}

func account(i int) string { return "acct" + strconv.Itoa(i) }

func newCluster(t *testing.T, cfg Config) *Cluster {
	t.Helper()
	cfg.Procs = procs
	c, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func agree(t *testing.T, c *Cluster) {
	t.Helper()
	if err := c.Settle(5000); err != nil {
		t.Fatal(err)
	}
	var want [32]byte
	first := true
	for i := range c.reps {
		if !c.Up(i) {
			continue
		}
		d := c.Digest(i)
		if first {
			want, first = d, false
		} else if d != want {
			t.Fatalf("replica %d differs from the first", i)
		}
	}
	if c.Divergences != 0 {
		t.Fatalf("%d results differed between replicas", c.Divergences)
	}
}

func TestLocksGrantInOrder(t *testing.T) {
	l := newLockTable()
	if l.acquire(1, nil, []string{"a"}) != 0 {
		t.Fatal("first writer waited")
	}
	if l.acquire(2, []string{"a"}, nil) != 1 || l.acquire(3, []string{"a"}, nil) != 1 {
		t.Fatal("readers got past a writer")
	}
	if l.acquire(4, nil, []string{"a", "b"}) != 1 {
		t.Fatal("writer got past readers")
	}
	if l.acquire(5, []string{"b"}, nil) != 1 {
		t.Fatal("reader of b got past the writer queued before it")
	}
	if got := l.release(1); !reflect.DeepEqual(got, []uint64{2, 3}) {
		t.Fatalf("after the first writer, ready %v: want both readers", got)
	}
	if got := l.release(2); len(got) != 0 {
		t.Fatalf("one reader left, but %v is ready", got)
	}
	if got := l.release(3); !reflect.DeepEqual(got, []uint64{4}) {
		t.Fatalf("ready %v, want the writer", got)
	}
	if l.waiting() != 1 {
		t.Fatalf("%d waiting, want 5 behind 4", l.waiting())
	}
	if got := l.release(4); !reflect.DeepEqual(got, []uint64{5}) {
		t.Fatalf("ready %v, want 5", got)
	}
	l.release(5)
	if len(l.queues) != 0 || len(l.held) != 0 || len(l.need) != 0 {
		t.Fatal("locks left behind")
	}
}

func TestLocksReadWriteSameKey(t *testing.T) {
	l := newLockTable()
	l.acquire(1, []string{"a"}, []string{"a"}) // reads and writes: exclusive, one request
	if l.acquire(2, []string{"a"}, nil) != 1 {
		t.Fatal("reader joined a writer")
	}
	if got := l.release(1); !reflect.DeepEqual(got, []uint64{2}) {
		t.Fatalf("ready %v", got)
	}
}

func TestTransferAndAbort(t *testing.T) {
	c := newCluster(t, Config{Seed: 1})
	var tickets []*Ticket
	submit := func(i int, tx Txn) *Ticket {
		tk, err := c.Submit(i, tx)
		if err != nil {
			t.Fatal(err)
		}
		tickets = append(tickets, tk)
		return tk
	}
	submit(0, Txn{ID: "d1", Proc: "deposit", Writes: []string{account(1)}})
	tr := submit(1, Txn{ID: "t1", Proc: "transfer", Args: []byte("300"), Writes: []string{account(1), account(2)}})
	bad := submit(2, Txn{ID: "t2", Proc: "transfer", Args: []byte("5000"), Writes: []string{account(1), account(3)}})
	if _, err := c.Wait(bad, 500); err != nil {
		t.Fatal(err)
	}
	if r := bad.Result(); r.Committed || r.Err == "" {
		t.Fatalf("an overdraft committed: %+v", r)
	}
	if _, err := c.Wait(tr, 500); err != nil || !tr.Result().Committed {
		t.Fatalf("the transfer did not commit: %v %+v", err, tr.Result())
	}
	agree(t, c)
	for i := 0; i < 3; i++ {
		if v, _ := c.Get(i, account(1)); string(v) != "700" {
			t.Errorf("replica %d: acct1 = %q, want 700", i, v)
		}
		if v, _ := c.Get(i, account(2)); string(v) != "300" {
			t.Errorf("replica %d: acct2 = %q, want 300", i, v)
		}
		if _, ok := c.Get(i, account(3)); ok {
			t.Errorf("replica %d: an aborted transfer left acct3", i)
		}
	}
}

func TestProcedureFaultsAbort(t *testing.T) {
	c := newCluster(t, Config{Seed: 2})
	for _, tx := range []Txn{
		{ID: "snoop", Proc: "snoop"},
		{ID: "boom", Proc: "boom"},
		{ID: "none", Proc: "nonesuch"},
		{ID: "half", Proc: "half", Writes: []string{"h"}},
		{ID: "pair", Proc: "pair", Writes: []string{"p", "q"}},
	} {
		tk, _ := c.Submit(0, tx)
		if _, err := c.Wait(tk, 500); err != nil {
			t.Fatal(err)
		}
		want := tx.ID == "pair"
		if tk.Result().Committed != want {
			t.Errorf("%s: committed = %v, want %v (%s)", tx.ID, tk.Result().Committed, want, tk.Result().Err)
		}
	}
	agree(t, c)
	if _, ok := c.Get(1, "h"); ok {
		t.Error("an aborted transaction left its write")
	}
	if _, ok := c.Get(1, "p"); ok {
		t.Error("a deleted key is there")
	}
	if v, _ := c.Get(1, "q"); string(v) != "y" {
		t.Errorf("q = %q", v)
	}
}

// randomBank returns n random transactions over accounts, some touching one
// partition and some several, some read-only.
func randomBank(rng *rand.Rand, n, accounts int) []Txn {
	var out []Txn
	for i := 0; i < n; i++ {
		id := fmt.Sprintf("tx%d", i)
		switch rng.IntN(10) {
		case 0:
			out = append(out, Txn{ID: id, Proc: "deposit", Writes: []string{account(rng.IntN(accounts))}})
		case 1:
			var ks []string
			for j := 0; j < 1+rng.IntN(4); j++ {
				ks = append(ks, account(rng.IntN(accounts)))
			}
			out = append(out, Txn{ID: id, Proc: "total", Reads: ks})
		default:
			a := rng.IntN(accounts)
			b := (a + 1 + rng.IntN(accounts-1)) % accounts
			out = append(out, Txn{ID: id, Proc: "transfer", Args: []byte(strconv.Itoa(1 + rng.IntN(400))),
				Writes: []string{account(a), account(b)}})
		}
	}
	return out
}

// The point of the design: whatever the timing of messages, every replica ends
// in the state that running the log serially gives.
func TestReplicasEqualSerialExecution(t *testing.T) {
	for seed := uint64(1); seed <= 8; seed++ {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			c := newCluster(t, Config{Seed: seed, Partitions: 1 + int(seed)%4, MaxDelay: 1 + int(seed)%5, Epoch: 1 + int(seed)%7})
			rng := rand.New(rand.NewPCG(seed, 99))
			for i, tx := range randomBank(rng, 150, 12) {
				if _, err := c.Submit(i%3, tx); err != nil {
					t.Fatal(err)
				}
				if i%10 == 0 {
					c.Step()
				}
			}
			agree(t, c)
			if got, want := len(c.Log(0)), 150; got != want {
				t.Fatalf("%d transactions in the order, want %d", got, want)
			}
			if !reflect.DeepEqual(c.Log(0), c.Log(2)) {
				t.Fatal("two replicas ordered differently")
			}
			serial := Serial(procs, c.Log(0))
			if Digest(serial) != c.Digest(1) {
				t.Fatal("a replica differs from running its log one transaction at a time")
			}
		})
	}
}

// Money is neither made nor lost: deposits are the only source.
func TestMoneyIsConserved(t *testing.T) {
	c := newCluster(t, Config{Seed: 5, Partitions: 4})
	rng := rand.New(rand.NewPCG(5, 6))
	deposits := 0
	for i, tx := range randomBank(rng, 300, 8) {
		if tx.Proc == "deposit" {
			deposits++
		}
		c.Submit(i%3, tx)
	}
	agree(t, c)
	sum := 0
	for _, v := range c.Data(0) {
		n, _ := strconv.Atoi(string(v))
		sum += n
	}
	if sum != 1000*deposits {
		t.Fatalf("total %d, deposited %d", sum, 1000*deposits)
	}
}

func TestSameSeedSameRun(t *testing.T) {
	run := func() ([]Txn, Stats) {
		c := newCluster(t, Config{Seed: 3, Drop: 0.05})
		for i, tx := range randomBank(rand.New(rand.NewPCG(3, 3)), 80, 6) {
			c.Submit(i%3, tx)
		}
		agree(t, c)
		return c.Log(0), c.Stats()
	}
	l1, s1 := run()
	l2, s2 := run()
	if !reflect.DeepEqual(l1, l2) || s1 != s2 {
		t.Fatal("two runs from one seed differ")
	}
}

func TestDroppedRaftMessages(t *testing.T) {
	c := newCluster(t, Config{Seed: 9, Drop: 0.25})
	for i, tx := range randomBank(rand.New(rand.NewPCG(9, 9)), 60, 6) {
		c.Submit(i%3, tx)
	}
	agree(t, c)
	if len(c.Log(1)) != 60 {
		t.Fatalf("%d in the order", len(c.Log(1)))
	}
}

func TestResubmitRunsOnce(t *testing.T) {
	c := newCluster(t, Config{Seed: 4})
	tx := Txn{ID: "once", Proc: "deposit", Writes: []string{"acct"}}
	for i := 0; i < 3; i++ {
		if _, err := c.Submit(i, tx); err != nil {
			t.Fatal(err)
		}
	}
	agree(t, c)
	if _, err := c.Submit(0, tx); err != nil {
		t.Fatal(err)
	}
	agree(t, c)
	if v, _ := c.Get(2, "acct"); string(v) != "1000" {
		t.Fatalf("acct = %q: the deposit ran more than once", v)
	}
	if len(c.Log(0)) != 1 {
		t.Fatalf("%d in the order", len(c.Log(0)))
	}
}

func TestSnapshotOfReadOnlySeesWholeTransfers(t *testing.T) {
	// A read of two accounts is ordered with the transfers between them, so it
	// never sees one side of a transfer.
	c := newCluster(t, Config{Seed: 8, Partitions: 2, Place: func(k string, n int) int {
		if k == "left" {
			return 0
		}
		return 1
	}})
	c.Submit(0, Txn{ID: "seed", Proc: "deposit", Writes: []string{"left"}})
	agree(t, c)
	var reads []*Ticket
	for i := 0; i < 40; i++ {
		c.Submit(i%3, Txn{ID: fmt.Sprint("mv", i), Proc: "transfer", Args: []byte("7"), Writes: []string{"left", "right"}})
		tk, _ := c.Submit((i+1)%3, Txn{ID: fmt.Sprint("sum", i), Proc: "total", Reads: []string{"left", "right"}})
		reads = append(reads, tk)
		c.Step()
	}
	agree(t, c)
	for _, tk := range reads {
		if string(tk.Result().Value) != "1000" {
			t.Fatalf("%s saw a total of %s", tk.ID, tk.Result().Value)
		}
	}
	if c.Stats().RemoteReads == 0 {
		t.Fatal("no values crossed partitions")
	}
}

func TestIndependentTransactionsRunTogether(t *testing.T) {
	// Transactions on different keys do not wait for each other: nothing is
	// in the lock table behind another when they are admitted.
	c := newCluster(t, Config{Seed: 6, Partitions: 1})
	for i := 0; i < 20; i++ {
		c.Submit(0, Txn{ID: fmt.Sprint("d", i), Proc: "deposit", Writes: []string{account(i)}})
	}
	agree(t, c)
	if c.Stats().LockWaits != 0 {
		t.Fatalf("%d waited on disjoint keys", c.Stats().LockWaits)
	}
	// With one partition a transaction finishes the moment it is admitted.
	// Across two it holds its locks until the values arrive, and the rest wait.
	two := newCluster(t, Config{Seed: 6, Partitions: 2, Place: func(k string, n int) int {
		if k == "hot" {
			return 0
		}
		return 1
	}})
	for i := 0; i < 20; i++ {
		two.Submit(0, Txn{ID: fmt.Sprint("e", i), Proc: "deposit", Writes: []string{"hot", fmt.Sprint("cold", i)}})
	}
	agree(t, two)
	if two.Stats().LockWaits == 0 {
		t.Fatal("twenty writers of one key never waited")
	}
	if v, _ := two.Get(0, "hot"); string(v) != "20000" {
		t.Fatalf("hot = %s", v)
	}
}

func TestCrashAndReplay(t *testing.T) {
	c := newCluster(t, Config{Seed: 11})
	rng := rand.New(rand.NewPCG(11, 11))
	txs := randomBank(rng, 120, 9)
	for i, tx := range txs[:60] {
		c.Submit(i%3, tx)
	}
	agree(t, c)
	before := c.Digest(2)
	c.Crash(2)
	for i, tx := range txs[60:] {
		if _, err := c.Submit(i%2, tx); err != nil {
			t.Fatal(err)
		}
	}
	agree(t, c)
	if c.Digest(0) == before {
		t.Fatal("the work after the crash changed nothing")
	}
	if err := c.Recover(2); err != nil {
		t.Fatal(err)
	}
	agree(t, c)
	if !reflect.DeepEqual(c.Log(2), c.Log(0)) || c.Digest(2) != c.Digest(0) {
		t.Fatal("the recovered replica differs")
	}
	if c.Divergences != 0 {
		t.Fatal("replaying the log gave other results than the first run")
	}
}

func TestLeaderCrash(t *testing.T) {
	c := newCluster(t, Config{Seed: 12})
	rng := rand.New(rand.NewPCG(12, 12))
	txs := randomBank(rng, 90, 9)
	for i, tx := range txs[:30] {
		c.Submit(i%3, tx)
	}
	agree(t, c)
	lead := c.Leader()
	for i, tx := range txs[30:60] {
		c.Submit((lead+1+i%2)%3, tx)
	}
	c.Crash(lead) // while its followers' batches may be in its hands
	c.Step()
	for _, tx := range txs[60:] {
		if _, err := c.Submit((lead+1)%3, tx); err != nil {
			t.Fatal(err)
		}
	}
	agree(t, c)
	if n := len(c.Log((lead + 1) % 3)); n != 90 {
		t.Fatalf("%d transactions ordered, want 90", n)
	}
	if err := c.Recover(lead); err != nil {
		t.Fatal(err)
	}
	agree(t, c)
	if c.Digest(lead) != c.Digest((lead+1)%3) {
		t.Fatal("the old leader came back different")
	}
}

func TestLostBufferIsSubmittedAgain(t *testing.T) {
	c := newCluster(t, Config{Seed: 13, Epoch: 50})
	tk, _ := c.Submit(2, Txn{ID: "lost", Proc: "deposit", Writes: []string{"k"}})
	c.Crash(2) // before its sequencer's epoch ended
	if _, err := c.Submit(2, Txn{ID: "x", Proc: "deposit"}); err == nil {
		t.Fatal("a crashed replica took a transaction")
	}
	if _, err := c.Wait(tk, 300); err == nil {
		t.Fatal("a transaction that never left the buffer finished")
	}
	tk2, err := c.Submit(0, Txn{ID: "lost", Proc: "deposit", Writes: []string{"k"}})
	if err != nil || tk2 != tk {
		t.Fatal("the same ID did not give the same ticket")
	}
	if _, err := c.Wait(tk, 500); err != nil {
		t.Fatal(err)
	}
	agree(t, c)
	if v, _ := c.Get(0, "k"); string(v) != "1000" {
		t.Fatalf("k = %q", v)
	}
}

// A planned transaction: "move 1 from the account that ptr names to the one
// after it". Its keys depend on ptr.
func init() {
	procs["follow"] = func(c *Ctx) error {
		ptr, _ := c.Get("ptr")
		if string(ptr) != string(c.Args()) { // the plan assumed another
			return ErrRestart
		}
		n, _ := strconv.Atoi(string(ptr))
		put(c, account(n), balance(c, account(n))+1)
		return nil
	}
	procs["setptr"] = func(c *Ctx) error { c.Put("ptr", c.Args()); return nil }
}

func followPlan(read func(string) ([]byte, bool)) Txn {
	ptr, _ := read("ptr")
	n, _ := strconv.Atoi(string(ptr))
	return Txn{Args: ptr, Reads: []string{"ptr"}, Writes: []string{account(n)}}
}

func TestPlannedTransactionRestarts(t *testing.T) {
	c := newCluster(t, Config{Seed: 14})
	set := func(v string) {
		tk, _ := c.Submit(0, Txn{ID: "set" + v, Proc: "setptr", Args: []byte(v), Writes: []string{"ptr"}})
		if _, err := c.Wait(tk, 500); err != nil {
			t.Fatal(err)
		}
	}
	set("3")
	agree(t, c)
	// The plan is made, and then the pointer moves before the transaction runs.
	plan := followPlan(func(k string) ([]byte, bool) { return c.Get(0, k) })
	plan.ID, plan.Proc = "stale", "follow"
	set("5")
	agree(t, c)
	tk, _ := c.Submit(0, plan)
	if _, err := c.Wait(tk, 500); err != nil {
		t.Fatal(err)
	}
	if r := tk.Result(); r.Committed || !r.Restart {
		t.Fatalf("a stale plan ran: %+v", r)
	}
	agree(t, c)
	if _, ok := c.Get(1, account(3)); ok {
		t.Fatal("a stale plan wrote")
	}
	res, plans, err := c.Planned(1, "fresh", "follow", followPlan, 4, 500)
	if err != nil || !res.Committed || plans != 1 {
		t.Fatalf("planned: %+v, %d plans, %v", res, plans, err)
	}
	agree(t, c)
	if v, _ := c.Get(2, account(5)); string(v) != "1" {
		t.Fatalf("acct5 = %q", v)
	}
}

func TestPlannedGivesUp(t *testing.T) {
	c := newCluster(t, Config{Seed: 15})
	flip := 0
	_, plans, err := c.Planned(0, "never", "follow", func(read func(string) ([]byte, bool)) Txn {
		flip++ // a plan that is always wrong
		return Txn{Args: []byte("wrong" + fmt.Sprint(flip)), Reads: []string{"ptr"}, Writes: []string{account(1)}}
	}, 3, 500)
	if err == nil || plans != 3 {
		t.Fatalf("plans %d, err %v", plans, err)
	}
	if c.Stats().Restarts != 3 {
		t.Fatalf("%d restarts", c.Stats().Restarts)
	}
}

func TestBadUse(t *testing.T) {
	for _, cfg := range []Config{{Replicas: -1}, {Epoch: -2}, {Drop: 1}, {MaxDelay: -1}} {
		if _, err := New(cfg); err == nil {
			t.Errorf("%+v was accepted", cfg)
		}
	}
	c := newCluster(t, Config{Seed: 1})
	if _, err := c.Submit(0, Txn{Proc: "deposit"}); err == nil {
		t.Error("a transaction with no ID was accepted")
	}
	tk, _ := c.Submit(0, Txn{ID: "w", Proc: "deposit", Writes: []string{"a"}})
	if _, err := c.Wait(tk, 1); err == nil {
		t.Error("waited for one step")
	}
	if c.Settle(1) == nil {
		t.Error("settled at once with a transaction waiting")
	}
	one, err := New(Config{Replicas: 1, Partitions: 1, Procs: procs})
	if err != nil {
		t.Fatal(err)
	}
	tk, _ = one.Submit(0, Txn{ID: "solo", Proc: "deposit", Writes: []string{"a"}})
	if _, err := one.Wait(tk, 200); err != nil {
		t.Fatal(err)
	}
}

func TestManyPartitionsPlacement(t *testing.T) {
	seen := map[int]bool{}
	for i := 0; i < 100; i++ {
		seen[owner(account(i), 5)] = true
	}
	if len(seen) != 5 {
		t.Fatalf("keys reached %d of 5 partitions", len(seen))
	}
	d1 := Digest(map[string][]byte{"a": []byte("bc")})
	d2 := Digest(map[string][]byte{"ab": []byte("c")})
	if d1 == d2 {
		t.Fatal("digest does not tell keys from values")
	}
}

// The agreement is on the order. Let two replicas take the same batches in
// different orders, and they are different databases.
func TestOrderIsWhatAgrees(t *testing.T) {
	c := newCluster(t, Config{Seed: 7, Epoch: 20})
	c.unsafeReverse = true
	for _, tx := range randomBank(rand.New(rand.NewPCG(7, 7)), 100, 5) {
		c.Submit(0, tx)
	}
	if err := c.Settle(5000); err != nil {
		t.Fatal(err)
	}
	if c.Digest(0) == c.Digest(1) {
		t.Fatal("replicas that ordered differently ended the same: the tests cannot tell")
	}
}

func TestRemoteReadsOnlyAcrossPartitions(t *testing.T) {
	c := newCluster(t, Config{Seed: 7, Partitions: 1})
	for i, tx := range randomBank(rand.New(rand.NewPCG(7, 7)), 50, 5) {
		c.Submit(i%3, tx)
	}
	agree(t, c)
	if c.Stats().RemoteReads != 0 {
		t.Fatalf("%d remote reads with one partition", c.Stats().RemoteReads)
	}
}
