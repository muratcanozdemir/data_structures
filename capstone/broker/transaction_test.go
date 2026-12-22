package broker

import (
	"fmt"
	"testing"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/gobs"
)

func TestTransactionsCommitOnce(t *testing.T) {
	clock := func() time.Duration { return 0 }
	m, index := newCoordinator(time.Hour, clock), uint64(0)
	run := func(c groupCommand) any {
		t.Helper()
		index++
		data, _ := gobs.Encode(c)
		result, err := m.Apply(index, data)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	a := run(groupCommand{Op: "join", Group: "g/t", Member: "a", Partitions: 2}).(Assignment)
	transact := func(tx Transaction) transactionResult {
		group := ""
		if tx.Group != "" {
			group = "g/t"
		}
		return run(groupCommand{Op: "transact", Group: group, Member: tx.Member, Partitions: 2, Transaction: &tx}).(transactionResult)
	}
	out := []Outgoing{{Topic: "t", Value: "v"}}
	read := Transaction{Group: "g", Topic: "t", Member: "a", Generation: a.Generation, Offsets: map[int]uint64{0: 3}, Messages: out}
	if got := transact(read); got.Duplicate || got.refused != "" {
		t.Fatal(got)
	}
	if got := transact(read); !got.Duplicate || len(m.state.Outbox) != 1 {
		t.Fatal("committed again:", got)
	}
	for name, change := range map[string]func(*Transaction){
		"half done":       func(x *Transaction) { x.Offsets = map[int]uint64{0: 3, 1: 1} },
		"old generation":  func(x *Transaction) { x.Generation-- },
		"not its share":   func(x *Transaction) { x.Offsets = map[int]uint64{5: 1} },
		"a stranger's":    func(x *Transaction) { x.Member = "b" },
		"over the limits": func(x *Transaction) { x.Offsets, x.Messages = map[int]uint64{1: 9}, make([]Outgoing, maxOutbox) },
	} {
		tx := read
		change(&tx)
		if got := transact(tx); got.refused == "" && !got.full {
			t.Error(name, "was taken")
		}
	}
	if m.state.Groups["g/t"].Offsets[1] != 0 || len(m.state.Outbox) != 1 {
		t.Fatal("a refused transaction left something behind")
	}

	// One that reads nothing is told apart by its sender's number.
	send := Transaction{Producer: "p", Seq: 1, Messages: out}
	transact(send)
	if got := transact(send); !got.Duplicate || len(m.state.Outbox) != 2 {
		t.Fatal(got)
	}

	// The outbox survives a snapshot, and is marked off in order.
	snapshot, err := m.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	other := newCoordinator(time.Hour, clock)
	if err := other.Restore(index, snapshot); err != nil || len(other.state.Outbox) != 2 ||
		other.state.Senders["p"] != 1 || other.state.Queued != 2 {
		t.Fatal(err, other.state)
	}
	run(groupCommand{Op: "relayed", Relayed: 1})
	if len(m.state.Outbox) != 1 || m.state.Outbox[0].Number != 2 {
		t.Fatal(m.state.Outbox)
	}
}

func TestTransactionsAreChecked(t *testing.T) {
	s := &Server{config: Config{Topics: map[string]int{"t": 1}}}
	for i, bad := range []Transaction{
		{},
		{Group: "g", Topic: "nowhere", Member: "a", Offsets: map[int]uint64{0: 1}},
		{Group: "g", Topic: "t", Offsets: map[int]uint64{0: 1}},
		{Group: "g", Topic: "t", Member: "a"},
		{Producer: "p"},
		{Producer: "p", Seq: 1, Offsets: map[int]uint64{0: 1}},
		{Producer: "p", Seq: 1, Messages: make([]Outgoing, maxOutgoing+1)},
		{Producer: "p", Seq: 1, Messages: []Outgoing{{Topic: "nowhere"}}},
		{Producer: "p", Seq: 1, Messages: []Outgoing{{Topic: "t", Headers: map[string]string{"": fmt.Sprint()}}}},
	} {
		if s.checkTransaction(bad) == nil {
			t.Error(i, "accepted", bad)
		}
	}
}
