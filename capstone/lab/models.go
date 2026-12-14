package lab

import (
	"fmt"
	"strconv"
	"strings"
)

// Write sets a register; its Output is unused. Read returns it in Output.
type (
	Write struct{ Value string }
	Read  struct{}
)

// Register is a value that can be written and read: a key in the store, or a
// consumer group's committed offset. Empty means absent.
var Register = Model{Step: func(state string, op Op) (string, bool) {
	if in, ok := op.Input.(Write); ok {
		return in.Value, true
	}
	return state, op.Unknown || op.Output == state
}}

// Append adds to a log and returns the offset in Output. ReadLog returns the
// whole log, comma separated.
type (
	Append  struct{ Value string }
	ReadLog struct{}
)

// Log is one partition of the broker.
var Log = Model{Step: func(state string, op Op) (string, bool) {
	in, ok := op.Input.(Append)
	if !ok {
		return state, op.Unknown || op.Output == state
	}
	length := 0
	if state != "" {
		length = strings.Count(state, ",") + 1
		state += ","
	}
	return state + in.Value, op.Unknown || op.Output == length
}}

// Acquire and Release are the lock operations; both answer with a Grant.
type (
	Acquire struct {
		Owner string
		Sent  int // when the client asked, for locks that expire
	}
	Renew struct {
		Owner string
		Token uint64
		Sent  int
	}
	Release struct {
		Owner string
		Token uint64
	}
	Grant struct {
		OK     bool
		Holder string
		Token  uint64
		Got    int // when the client heard, for locks that expire
	}
)

// Lock is a lock that never expires within a test. Beyond mutual exclusion it
// requires every grant's fencing token to exceed all earlier ones. The state is
// "holder token highest"; a token of 0 means the holder's is not known, because
// the reply to its acquire was lost.
var Lock = Model{Initial: "- 0 0", Step: func(state string, op Op) (string, bool) {
	var holder string
	var token, highest uint64
	fmt.Sscan(state, &holder, &token, &highest)
	out, _ := op.Output.(Grant)
	encode := func(holder string, token, highest uint64) string {
		return holder + " " + strconv.FormatUint(token, 10) + " " + strconv.FormatUint(highest, 10)
	}
	refused := func() (string, bool) {
		want := holder
		if want == "-" {
			want = ""
		}
		return state, op.Unknown || (!out.OK && out.Holder == want)
	}
	switch in := op.Input.(type) {
	case Acquire:
		if holder != "-" && holder != in.Owner {
			return refused()
		}
		if op.Unknown {
			return encode(in.Owner, 0, highest), true
		}
		return encode(in.Owner, out.Token, out.Token), out.OK && out.Token > highest
	case Release:
		if holder != in.Owner || token != in.Token || token == 0 {
			return refused()
		}
		return encode("-", 0, highest), op.Unknown || out.OK
	}
	return state, false
}}

// ANCHOR: leases

// Leases is a lock that expires, for a test that knows when each request was
// sent and answered. However the clocks behave, nothing may take the lock from
// its holder until soonest has passed since the holder last asked for it.
// Fencing tokens must still only grow. The state is "holder token highest
// since".
func Leases(soonest int) Model {
	return Model{Initial: "- 0 0 0", Step: func(state string, op Op) (string, bool) {
		var holder string
		var token, highest uint64
		var since int
		fmt.Sscan(state, &holder, &token, &highest, &since)
		out, _ := op.Output.(Grant)
		var owner string
		var sent int
		var with uint64
		switch in := op.Input.(type) {
		case Acquire:
			owner, sent = in.Owner, in.Sent
		case Renew:
			owner, sent, with = in.Owner, in.Sent, in.Token
		case Release:
			owner, with = in.Owner, in.Token
		}
		encode := func(holder string, token, highest uint64, since int) string {
			return fmt.Sprint(holder, " ", token, " ", highest, " ", since)
		}
		// The lease may have run out by the time this was answered.
		over := holder != "-" && (op.Unknown || out.Got-since >= soonest)
		free := encode("-", 0, highest, 0)

		if _, acquire := op.Input.(Acquire); acquire {
			switch {
			case op.Unknown && (holder == "-" || holder == owner || over):
				return encode(owner, 0, highest, sent), true
			case op.Unknown:
				return state, true
			case out.OK:
				ok := (holder == "-" || holder == owner || over) && out.Token > highest
				return encode(owner, out.Token, out.Token, sent), ok
			}
			return state, holder != "-" && holder != owner && out.Holder == holder
		}
		if holder == owner && token == with && with != 0 && (op.Unknown || out.OK) {
			if _, renew := op.Input.(Renew); renew {
				return encode(holder, token, highest, sent), true
			}
			return free, true
		}
		switch {
		case op.Unknown:
			return state, true
		case out.OK:
			return state, false
		case out.Holder == "" && (holder == "-" || over):
			return free, true
		}
		// Refused, naming the holder: not the asker's lease, or not its token.
		return state, holder != "-" && out.Holder == holder && (holder != owner || token != with)
	}}
}

// ANCHOR_END: leases

// ANCHOR: bank

// Transfer moves one unit between two accounts, having read their balances as
// SawFrom and SawTo in the same transaction. Audit reads every balance.
type (
	Transfer struct {
		From, To       int
		SawFrom, SawTo int
	}
	Audit struct{}
)

// Accounts is how many accounts the bank has, and Opening what each starts with.
const (
	Accounts = 4
	Opening  = 100
)

// Bank is every account together, so it demands that each transaction takes
// effect at one instant, whatever shards its rows are on. The state is the
// balances, space separated.
var Bank = Model{Initial: strings.TrimSpace(strings.Repeat(fmt.Sprint(Opening, " "), Accounts)),
	Step: func(state string, op Op) (string, bool) {
		in, transfer := op.Input.(Transfer)
		if !transfer {
			return state, op.Unknown || op.Output == state
		}
		balances := strings.Fields(state)
		if balances[in.From] != strconv.Itoa(in.SawFrom) || balances[in.To] != strconv.Itoa(in.SawTo) {
			return state, false // it computed its writes from other values
		}
		balances[in.From], balances[in.To] = strconv.Itoa(in.SawFrom-1), strconv.Itoa(in.SawTo+1)
		return strings.Join(balances, " "), true
	}}

// ANCHOR_END: bank
