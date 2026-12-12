// Package ledger is a ledger that nobody has to take on trust. Replicas order
// transfers with HotStuff, each batch goes into a transparency log, and a STARK
// proves that the batch was applied by the rules. A reader checks all three
// without holding the balances or running the transfers.
package ledger

import (
	"crypto/ed25519"
	"encoding/binary"
	"errors"
	"fmt"
	"slices"

	"github.com/muratcanozdemir/data_structures/capstone/poseidon"
	"github.com/muratcanozdemir/data_structures/capstone/stark"
)

// ANCHOR: transfer

const (
	depth      = 7
	Accounts   = 1 << depth // accounts in a ledger
	MaxBalance = 1<<32 - 1  // the most an account or a transfer may hold
	MaxBatch   = 7          // transfers in one proof
)

// Transfer moves Amount from one account to another. Nonce counts the sender's
// transfers, so that none can be carried out twice.
type Transfer struct {
	From      int    `json:"from"`
	To        int    `json:"to"`
	Amount    uint64 `json:"amount"`
	Nonce     uint64 `json:"nonce"`
	Signature []byte `json:"signature"`
}

func (t Transfer) signed() []byte {
	return fmt.Appendf(nil, "ledger/transfer\n%d\n%d\n%d\n%d\n", t.From, t.To, t.Amount, t.Nonce)
}

// Sign signs the transfer with the sender's key.
func (t Transfer) Sign(key ed25519.PrivateKey) Transfer {
	t.Signature = ed25519.Sign(key, t.signed())
	return t
}

// ANCHOR_END: transfer

// wellFormed checks what needs no balances.
func (t Transfer) wellFormed() error {
	switch {
	case t.From < 0 || t.From >= Accounts || t.To < 0 || t.To >= Accounts:
		return errors.New("no such account")
	case t.Amount > MaxBalance:
		return errors.New("amount too large")
	case t.Nonce >= stark.P-1:
		return errors.New("nonce too large")
	}
	return nil
}

// Account is what the ledger holds about one owner.
type Account struct {
	Balance uint64 `json:"balance"`
	Nonce   uint64 `json:"nonce"`
}

func (a Account) leaf() poseidon.Digest {
	return poseidon.Hash(stark.Elem(a.Balance), stark.Elem(a.Nonce))
}

// Digest is the root of the accounts' Merkle tree.
type Digest = poseidon.Digest

// ANCHOR: state

// State is every account, under a Merkle tree whose root stands for them all.
type State struct {
	accounts []Account
	// tree[0] holds the leaves' hashes and tree[depth][0] the root.
	tree [depth + 1][]Digest
}

// NewState starts a ledger with the given balances in its first accounts.
func NewState(balances []uint64) (*State, error) {
	if len(balances) > Accounts {
		return nil, fmt.Errorf("ledger: at most %d accounts", Accounts)
	}
	s := &State{accounts: make([]Account, Accounts)}
	for i, b := range balances {
		if b > MaxBalance {
			return nil, errors.New("ledger: balance too large")
		}
		s.accounts[i].Balance = b
	}
	s.tree[0] = make([]Digest, Accounts)
	for i, a := range s.accounts {
		s.tree[0][i] = a.leaf()
	}
	for level := 1; level <= depth; level++ {
		s.tree[level] = make([]Digest, Accounts>>level)
		for i := range s.tree[level] {
			s.tree[level][i] = poseidon.Pair(s.tree[level-1][2*i], s.tree[level-1][2*i+1])
		}
	}
	return s, nil
}

// Root commits to every balance and nonce.
func (s *State) Root() Digest { return s.tree[depth][0] }

// Account returns one account.
func (s *State) Account(i int) Account { return s.accounts[i] }

func (s *State) set(i int, a Account) {
	s.accounts[i] = a
	s.tree[0][i] = a.leaf()
	for level := 1; level <= depth; level++ {
		i /= 2
		s.tree[level][i] = poseidon.Pair(s.tree[level-1][2*i], s.tree[level-1][2*i+1])
	}
}

// Apply carries a transfer out, or says why it cannot be. Signatures are the
// caller's business.
func (s *State) Apply(t Transfer) error {
	if err := t.wellFormed(); err != nil {
		return err
	}
	from := s.accounts[t.From]
	switch {
	case t.Nonce != from.Nonce:
		return fmt.Errorf("nonce %d, expected %d", t.Nonce, from.Nonce)
	case t.Amount > from.Balance:
		return errors.New("insufficient funds")
	case t.From != t.To && s.accounts[t.To].Balance+t.Amount > MaxBalance:
		return errors.New("the receiver would hold too much")
	}
	s.set(t.From, Account{from.Balance - t.Amount, from.Nonce + 1})
	to := s.accounts[t.To] // read after the sender is written: they may be one
	s.set(t.To, Account{to.Balance + t.Amount, to.Nonce})
	return nil
}

// ANCHOR_END: state

// Clone copies the state.
func (s *State) Clone() *State {
	c := &State{accounts: slices.Clone(s.accounts)}
	for level := range s.tree {
		c.tree[level] = slices.Clone(s.tree[level])
	}
	return c
}

func digestBytes(out []byte, d Digest) []byte {
	for _, v := range d {
		out = binary.BigEndian.AppendUint64(out, uint64(v))
	}
	return out
}
