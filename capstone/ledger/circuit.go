package ledger

import (
	"errors"
	"math/bits"

	"github.com/muratcanozdemir/data_structures/capstone/poseidon"
	"github.com/muratcanozdemir/data_structures/capstone/stark"
)

// The trace proves a batch with one block of rows for each account a transfer
// touches: the sender, then the receiver. A block climbs the account tree from
// the leaf, hashing the account as it was and as it becomes side by side, with
// the same siblings. The first climb must arrive at the root the trace has
// carried this far, and the second gives the root carried on.

// ANCHOR: layout

const (
	segment   = 32                    // rows for one hash: the rounds, a rest, and the step up
	block     = segment * (depth + 1) // the leaf and each level above it
	perUpdate = 2 * block             // the sender's block and the receiver's

	// The columns of the trace.
	before = 0                       // the state hashing the account as it was
	after  = before + poseidon.Width // and as it becomes
	root   = after + poseidon.Width  // the root carried from block to block
	bit    = root + poseidon.Size    // what is left of the new balance to check
	width  = bit + 1
)

// The public columns: the round constants, then which rules hold on a row, then
// what the transfer says.
const (
	constant = iota
	isRound  = constant + poseidon.Width + iota - 1
	isRest
	upLeft  // the next hash has ours as its left input
	upRight // or as its right
	isBlockEnd
	isSender // the first row of a sender's block
	isReceiver
	isHalving // the rows that take the new balance apart
	isHalved  // the row after them
	amount
	nonce
	publicWidth
)

// ANCHOR_END: layout

// traceLength leaves at least one row after the last block, for its root.
func traceLength(transfers int) int {
	return 1 << bits.Len(uint(transfers*perUpdate))
}

// ANCHOR: public

// publicColumns lays out the rules for a batch. The verifier builds them
// itself, so a proof cannot choose which rules it is held to.
func publicColumns(batch []Transfer) [][]stark.Elem {
	length := traceLength(len(batch))
	p := make([][]stark.Elem, publicWidth)
	for i := range p {
		p[i] = make([]stark.Elem, length)
	}
	for n, t := range batch {
		for side, account := range [2]int{t.From, t.To} {
			start := n*perUpdate + side*block
			p[[2]int{isSender, isReceiver}[side]][start] = 1
			for i := range block {
				row, round, level := start+i, i%segment, i/segment
				p[amount][row], p[nonce][row] = stark.Elem(t.Amount), stark.Elem(t.Nonce)
				switch {
				case round < poseidon.Rounds:
					p[isRound][row] = 1
					for k := range poseidon.Width {
						p[constant+k][row] = poseidon.Constant(round, k)
					}
				case round == poseidon.Rounds:
					p[isRest][row] = 1
				case level == depth:
					p[isBlockEnd][row] = 1
				case account>>level&1 == 0:
					p[upLeft][row] = 1
				default:
					p[upRight][row] = 1
				}
				switch {
				case i < 32:
					p[isHalving][row] = 1
				case i == 32:
					p[isHalved][row] = 1
				}
			}
		}
	}
	return p
}

// ANCHOR_END: public

// ANCHOR: constraints

// constraints are zero between every row and the next of a correct trace. Each
// is a rule multiplied by the public column that says where it applies.
func constraints(row, next, p []stark.Elem) []stark.Elem {
	out := make([]stark.Elem, 0, 128)
	require := func(where, difference stark.Elem) { out = append(out, where.Mul(difference)) }

	for _, state := range [2]int{before, after} {
		hashed := poseidon.Round(row[state:state+poseidon.Width], p[constant:constant+poseidon.Width])
		for i := range poseidon.Width {
			require(p[isRound], next[state+i].Sub(hashed[i]))
			require(p[isRest], next[state+i].Sub(row[state+i]))
		}
		// Going up, our digest is one input and the rest of the rate is the
		// sibling. The capacity starts at zero.
		for i := range poseidon.Size {
			require(p[upLeft], next[state+i].Sub(row[state+i]))
			require(p[upRight], next[state+poseidon.Size+i].Sub(row[state+i]))
		}
		for i := poseidon.Rate; i < poseidon.Width; i++ {
			require(p[upLeft].Add(p[upRight]), next[state+i])
		}
	}
	// Both climbs meet the same siblings, so nothing else in the tree moves.
	for i := range poseidon.Size {
		require(p[upLeft], next[before+poseidon.Size+i].Sub(next[after+poseidon.Size+i]))
		require(p[upRight], next[before+i].Sub(next[after+i]))
	}

	// The old account was in the tree, and the new one gives the next root.
	for i := range poseidon.Size {
		require(p[isBlockEnd], row[before+i].Sub(row[root+i]))
		require(p[isBlockEnd], next[root+i].Sub(row[after+i]))
		require(stark.Elem(1).Sub(p[isBlockEnd]), next[root+i].Sub(row[root+i]))
	}

	// The leaves: an account is its balance and nonce, and zeros.
	leaf := p[isSender].Add(p[isReceiver])
	for i := 2; i < poseidon.Width; i++ {
		require(leaf, row[before+i])
		require(leaf, row[after+i])
	}
	require(p[isSender], row[after].Sub(row[before].Sub(p[amount])))
	require(p[isSender], row[before+1].Sub(p[nonce]))
	require(p[isSender], row[after+1].Sub(p[nonce].Add(1)))
	require(p[isReceiver], row[after].Sub(row[before].Add(p[amount])))
	require(p[isReceiver], row[after+1].Sub(row[before+1]))

	// The new balance is below 2^32: halving it, dropping a bit each time,
	// reaches zero in 32 steps. Without this a sender could go below zero,
	// which in this field is a huge balance.
	require(leaf, row[bit].Sub(row[after]))
	dropped := row[bit].Sub(next[bit].Add(next[bit]))
	require(p[isHalving], dropped.Mul(dropped.Sub(1)))
	require(p[isHalved], row[bit])
	return out
}

// statement is what a proof of a batch claims: applying these transfers to the
// accounts under from gives the accounts under to.
func statement(from, to Digest, batch []Transfer) (stark.AIR, error) {
	if len(batch) < 1 || len(batch) > MaxBatch {
		return stark.AIR{}, errors.New("ledger: bad batch size")
	}
	for _, t := range batch {
		if err := t.wellFormed(); err != nil {
			return stark.AIR{}, err
		}
	}
	air := stark.AIR{Name: "ledger/batch/1", Width: width, Degree: 8,
		Transition: constraints, Public: publicColumns(batch)}
	for i := range poseidon.Size {
		air.Boundary = append(air.Boundary,
			stark.Boundary{Row: 0, Column: root + i, Value: from[i]},
			stark.Boundary{Row: traceLength(len(batch)) - 1, Column: root + i, Value: to[i]})
	}
	return air, nil
}

// ANCHOR_END: constraints

// ANCHOR: trace

// traceOf runs a batch, writing down every step, and moves s forward.
func traceOf(s *State, batch []Transfer) ([][]stark.Elem, error) {
	check := s.Clone()
	for _, t := range batch {
		if err := check.Apply(t); err != nil {
			return nil, err
		}
	}
	return replay(s, batch, honest, nil), nil
}

// rule says what an account becomes when a transfer touches it as the sender
// (side 0) or the receiver (side 1).
type rule func(t Transfer, side int, was Account) Account

// tamper may change the two states as a hash starts: level 0 is the leaf of
// the block with this number.
type tamper func(block, level int, old, new *[poseidon.Width]stark.Elem)

func honest(t Transfer, side int, was Account) Account {
	if side == 0 {
		return Account{was.Balance - t.Amount, was.Nonce + 1}
	}
	return Account{was.Balance + t.Amount, was.Nonce}
}

// replay writes down what changing the accounts by a rule would look like.
// Only tests pass a rule other than the honest one, or a tamper, to cheat.
func replay(s *State, batch []Transfer, becomes rule, meddle tamper) [][]stark.Elem {
	trace := make([][]stark.Elem, traceLength(len(batch)))
	for i := range trace {
		trace[i] = make([]stark.Elem, width)
	}
	carried := s.Root()
	row := 0
	for _, t := range batch {
		for side, account := range [2]int{t.From, t.To} {
			was := s.accounts[account]
			is := becomes(t, side, was)
			carried = climb(trace[row:row+block], s, account, was, is, carried,
				func(level int, old, new *[poseidon.Width]stark.Elem) {
					if meddle != nil {
						meddle(row/block, level, old, new)
					}
				})
			s.set(account, is)
			row += block
		}
	}
	for ; row < len(trace); row++ {
		copy(trace[row][root:], carried[:])
	}
	return trace
}

// climb fills one block and returns the root with the account replaced.
func climb(rows [][]stark.Elem, s *State, account int, was, is Account, carried Digest,
	meddle func(level int, old, new *[poseidon.Width]stark.Elem)) Digest {
	old := poseidon.Start(stark.Elem(was.Balance), stark.Elem(was.Nonce))
	new := poseidon.Start(stark.Elem(is.Balance), stark.Elem(is.Nonce))
	left := new[0]
	for i, row := range rows {
		level, round := i/segment, i%segment
		if round == 0 && level > 0 {
			sibling := s.tree[level-1][account>>(level-1)^1]
			join := func(state [poseidon.Width]stark.Elem) [poseidon.Width]stark.Elem {
				ours, theirs := Digest(state[:poseidon.Size]), sibling
				if account>>(level-1)&1 == 1 {
					ours, theirs = theirs, ours
				}
				return poseidon.Start(append(ours[:], theirs[:]...)...)
			}
			old, new = join(old), join(new)
		}
		if round == 0 {
			meddle(level, &old, &new)
		}
		copy(row[before:], old[:])
		copy(row[after:], new[:])
		copy(row[root:], carried[:])
		if i <= 32 {
			row[bit] = left
			left = stark.Elem(uint64(left) >> 1)
		}
		if round < poseidon.Rounds {
			var c [poseidon.Width]stark.Elem
			for k := range c {
				c[k] = poseidon.Constant(round, k)
			}
			old, new = poseidon.Round(old[:], c[:]), poseidon.Round(new[:], c[:])
		}
	}
	return Digest(new[:poseidon.Size])
}

// ANCHOR_END: trace

// Prove applies a batch to s and proves that it did. On error s is unchanged.
func Prove(s *State, batch []Transfer) (*stark.Proof, error) {
	from := s.Root()
	next := s.Clone()
	for _, t := range batch {
		if err := next.Apply(t); err != nil {
			return nil, err
		}
	}
	air, err := statement(from, next.Root(), batch)
	if err != nil {
		return nil, err
	}
	trace, err := traceOf(s.Clone(), batch)
	if err != nil {
		return nil, err
	}
	proof, err := stark.Prove(air, trace)
	if err != nil {
		return nil, err
	}
	*s = *next
	return proof, nil
}
