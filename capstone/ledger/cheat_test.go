package ledger

import (
	"testing"

	"github.com/muratcanozdemir/data_structures/capstone/poseidon"
	"github.com/muratcanozdemir/data_structures/capstone/stark"
)

// claim is the statement a cheater would publish for a forged trace: the roots
// are whatever the trace starts and ends with.
func claim(t *testing.T, trace [][]stark.Elem, batch []Transfer) stark.AIR {
	var from, to Digest
	copy(from[:], trace[0][root:])
	copy(to[:], trace[len(trace)-1][root:])
	air, err := statement(from, to, batch)
	if err != nil {
		t.Fatal(err)
	}
	return air
}

// Each cheat writes down, faithfully, a change the rules do not allow.
func TestForgedChangesBreakTheRules(t *testing.T) {
	batch := []Transfer{move(0, 1, 30, 0)}
	// minus is a negative number as the field sees it.
	minus := func(n uint64) uint64 { return stark.P - n }
	change := func(side int, to func(Account) Account) rule {
		return func(t Transfer, s int, was Account) Account {
			is := honest(t, s, was)
			if s == side {
				is = to(is)
			}
			return is
		}
	}
	for name, cheat := range map[string]struct {
		balance uint64
		batch   []Transfer
		rule    rule
	}{
		"spending money that is not there": {10, batch, func(t Transfer, side int, was Account) Account {
			is := honest(t, side, was)
			if side == 0 {
				is.Balance = minus(20)
			}
			return is
		}},
		"the receiver getting more":   {100, batch, change(1, func(a Account) Account { a.Balance++; return a })},
		"the sender keeping it":       {100, batch, change(0, func(a Account) Account { a.Balance += 30; return a })},
		"a nonce left as it was":      {100, batch, change(0, func(a Account) Account { a.Nonce--; return a })},
		"the receiver's nonce moving": {100, batch, change(1, func(a Account) Account { a.Nonce++; return a })},
		"an old transfer run again":   {100, []Transfer{batch[0], batch[0]}, honest},
		// The same, with the new nonce taken from the transfer: only the old
		// nonce gives it away.
		"an old transfer run again, renumbered": {100, []Transfer{batch[0], batch[0]},
			func(t Transfer, side int, was Account) Account {
				is := honest(t, side, was)
				if side == 0 {
					is.Nonce = t.Nonce + 1
				}
				return is
			}},
		"a transfer out of order":   {100, []Transfer{move(0, 1, 30, 5)}, honest},
		"a receiver over the limit": {100, batch, honest},
	} {
		s := state(t, cheat.balance, 5)
		if name == "a receiver over the limit" {
			s = state(t, cheat.balance, MaxBalance)
		}
		trace := replay(s, cheat.batch, cheat.rule, nil)
		if stark.Check(claim(t, trace, cheat.batch), trace) == nil {
			t.Errorf("%s: the rules allow it", name)
		}
	}
}

// A block whose two climbs, or whose start, do not match the carried root
// would let a cheater work on a tree of their own making.
func TestAnotherTreeBreaksTheRules(t *testing.T) {
	batch := []Transfer{move(0, 1, 30, 0)}
	real, rich := state(t, 10), state(t, 1000)
	trace := replay(rich.Clone(), batch, honest, nil)
	// Claim that it started from the real accounts.
	truth := real.Root()
	for i := range block {
		copy(trace[i][root:], truth[:])
	}
	if stark.Check(claim(t, trace, batch), trace) == nil {
		t.Error("accounts that are not in the tree can be spent")
	}
}

// Every number in the trace must be pinned down by some rule. A free one is
// not always a hole, but every hole is a free one.
func TestEveryCellIsConstrained(t *testing.T) {
	batch := []Transfer{move(5, 90, 30, 0)}
	s := state(t, 1, 2, 3, 4, 5, 100)
	trace := replay(s, batch, honest, nil)
	air := claim(t, trace, batch)
	holds := func(i int) bool { // the rules that look at row i
		public := func(i int) (row []stark.Elem) {
			for _, column := range air.Public {
				row = append(row, column[i])
			}
			return row
		}
		for j := max(i-1, 0); j <= min(i, len(trace)-2); j++ {
			for _, v := range air.Transition(trace[j], trace[j+1], public(j)) {
				if v != 0 {
					return false
				}
			}
		}
		for _, b := range air.Boundary {
			if b.Row == i && trace[i][b.Column] != b.Value {
				return false
			}
		}
		return true
	}
	used := len(batch) * perUpdate
	for i := range trace {
		if !holds(i) {
			t.Fatalf("row %d is wrong before anything was changed", i)
		}
		for c := range width {
			// Free by design: the states once the last block is done, and what
			// follows the range check.
			free := i >= used && c < root || c == bit && (i >= used || i%block > 32)
			trace[i][c] = trace[i][c].Add(1)
			if holds(i) != free {
				t.Errorf("row %d, column %d: free is %v", i, c, !free)
			}
			trace[i][c] = trace[i][c].Sub(1)
		}
		if t.Failed() {
			return
		}
	}
}

// These cheats hash something other than what the rules say goes in. Each
// trace is consistent everywhere else: every round of every hash is right.
func TestForgedHashInputsBreakTheRules(t *testing.T) {
	// The sender is the left child of its parent, or the right one.
	for _, sender := range []int{0, 1} {
		balances := []uint64{100, 100, 100, 100}
		leaf := func(a Account) Digest { return a.leaf() }
		set := func(state *[poseidon.Width]stark.Elem, at int, d Digest) { copy(state[at:], d[:]) }
		ours, theirs := poseidon.Size*(sender&1), poseidon.Size*(sender&1^1)
		receiver := 2 + sender // on the same side as the sender
		batch := []Transfer{move(sender, receiver, 30, 0)}
		for name, meddle := range map[string]tamper{
			// Check a rich account of one's own, then climb from the real one.
			"climbing from a leaf that was not checked": func(block, level int, old, new *[poseidon.Width]stark.Elem) {
				switch {
				case block == 0 && level == 0:
					old[0], new[0] = 1000, 970
				case block == 0 && level == 1:
					set(old, ours, leaf(Account{Balance: 100}))
				}
			},
			"a neighbour changed on the way up": func(block, level int, _, new *[poseidon.Width]stark.Elem) {
				if block == 1 && level == 1 {
					set(new, theirs, leaf(Account{Balance: 1_000_000}))
				}
			},
			"a hash that does not start from zero": func(block, level int, _, new *[poseidon.Width]stark.Elem) {
				if block == 1 && level == 1 {
					new[poseidon.Rate] = 1
				}
			},
			"an account left with something extra in it": func(block, level int, _, new *[poseidon.Width]stark.Elem) {
				if block == 1 && level == 0 {
					new[2] = 1
				}
			},
		} {
			s := state(t, balances...)
			// The range check follows the new balance that the leaf claims.
			becomes := honest
			if name == "climbing from a leaf that was not checked" {
				becomes = func(t Transfer, side int, was Account) Account {
					if side == 0 {
						was.Balance = 1000
					}
					return honest(t, side, was)
				}
			}
			trace := replay(s, batch, becomes, meddle)
			if stark.Check(claim(t, trace, batch), trace) == nil {
				t.Errorf("sender %d, %s: the rules allow it", sender, name)
			}
		}
	}
}

// Nothing may be in an account's hash but its balance and nonce, on the way in
// either: here the tree already holds such an account.
func TestAccountWithExtraContentCannotBeUsed(t *testing.T) {
	batch := []Transfer{move(0, 1, 3, 0)}
	s := state(t, 10)
	s.tree[0][0] = poseidon.Hash(10, 0, 1)
	for level, i := 1, 0; level <= depth; level++ {
		s.tree[level][i] = poseidon.Pair(s.tree[level-1][0], s.tree[level-1][1])
	}
	trace := replay(s, batch, honest, func(block, level int, old, _ *[poseidon.Width]stark.Elem) {
		if block == 0 && level == 0 {
			old[2] = 1
		}
	})
	if stark.Check(claim(t, trace, batch), trace) == nil {
		t.Error("the rules allow it")
	}
}

// The root carried on must be the one the last climb arrived at.
func TestRootCannotBeSwappedAtTheEnd(t *testing.T) {
	batch := []Transfer{move(0, 1, 3, 0)}
	trace := replay(state(t, 10), batch, honest, nil)
	other := state(t, 1_000_000).Root()
	for _, row := range trace[len(batch)*perUpdate:] {
		copy(row[root:], other[:])
	}
	if stark.Check(claim(t, trace, batch), trace) == nil {
		t.Error("the rules allow it")
	}
}
