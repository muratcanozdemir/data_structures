package ledger

import (
	"testing"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/stark"
)

func state(t testing.TB, balances ...uint64) *State {
	s, err := NewState(balances)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func move(from, to int, amount, nonce uint64) Transfer {
	return Transfer{From: from, To: to, Amount: amount, Nonce: nonce}
}

// check runs the batch and says what the constraints make of the trace.
func check(t *testing.T, s *State, batch []Transfer) error {
	from := s.Root()
	work := s.Clone()
	trace, err := traceOf(work, batch)
	if err != nil {
		t.Fatal(err)
	}
	air, err := statement(from, work.Root(), batch)
	if err != nil {
		t.Fatal(err)
	}
	return stark.Check(air, trace)
}

func TestHonestTracesSatisfyTheRules(t *testing.T) {
	for n := 1; n <= MaxBatch; n++ {
		var batch []Transfer
		for i := range n {
			batch = append(batch, move(0, i%3, uint64(i), uint64(i)))
		}
		if err := check(t, state(t, 100, 5), batch); err != nil {
			t.Fatalf("%d transfers: %v", n, err)
		}
	}
	edges := []Transfer{move(Accounts-1, 0, MaxBalance, 0), move(0, Accounts-1, MaxBalance, 0)}
	balances := make([]uint64, Accounts)
	balances[Accounts-1] = MaxBalance
	if err := check(t, state(t, balances...), edges); err != nil {
		t.Fatal(err)
	}
}

func TestProofOfABatch(t *testing.T) {
	s := state(t, 50, 20)
	from := s.Root()
	batch := []Transfer{move(0, 1, 30, 0), move(1, 2, 45, 0)}
	start := time.Now()
	proof, err := Prove(s, batch)
	if err != nil {
		t.Fatal(err)
	}
	proved := time.Since(start)
	air, err := statement(from, s.Root(), batch)
	if err != nil {
		t.Fatal(err)
	}
	start = time.Now()
	if err := stark.Verify(air, traceLength(len(batch)), proof); err != nil {
		t.Fatal(err)
	}
	bits, _ := stark.Soundness(air, traceLength(len(batch)))
	t.Logf("proved in %v, verified in %v, %.1f bits", proved, time.Since(start), bits)
	if bits < 80 {
		t.Errorf("only %.1f bits", bits)
	}

	// The proof is of these transfers between these roots, and nothing else.
	for name, other := range map[string]func() (Digest, Digest, []Transfer){
		"amount": func() (Digest, Digest, []Transfer) {
			return from, s.Root(), []Transfer{move(0, 1, 31, 0), batch[1]}
		},
		"receiver": func() (Digest, Digest, []Transfer) {
			return from, s.Root(), []Transfer{batch[0], move(1, 3, 45, 0)}
		},
		"order": func() (Digest, Digest, []Transfer) {
			return from, s.Root(), []Transfer{batch[1], batch[0]}
		},
		"start": func() (Digest, Digest, []Transfer) { return s.Root(), s.Root(), batch },
		"end":   func() (Digest, Digest, []Transfer) { return from, from, batch },
	} {
		air, err := statement(other())
		if err != nil {
			t.Fatal(err)
		}
		if stark.Verify(air, traceLength(len(batch)), proof) == nil {
			t.Errorf("accepted with another %s", name)
		}
	}
}
