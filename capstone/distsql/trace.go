package distsql

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/muratcanozdemir/data_structures/capstone/ring"
)

// Trace records what the shards and the oracle of a cluster did, to be checked
// against the TLA+ specification in spec/. Give every node the same one. It
// keeps everything in memory, so it is for tests.
type Trace struct {
	mu     sync.Mutex
	events []event
	at     map[position][]byte // what was applied there, as first seen
	shards map[string][]arc    // what each owned at first
	err    error
}

type position struct {
	group string
	index uint64
}

type event struct {
	Kind  string // apply, time, move, done, get or scan
	Group string
	Index uint64 // of the entry; for a read, of the last entry applied

	Command command  // apply
	Outcome outcome  // apply, move
	After   summary  // apply
	Time    uint64   // time
	Move    move     // move, done
	Request request  // get, scan
	Reply   response // get, scan
}

// summary is what a shard holds after a command.
type summary struct {
	Prepared []uint64
	Owned    []arc
	Epoch    uint64
	Frozen   bool
	Versions int
}

func (s *shard) summary() summary {
	out := summary{Prepared: slices.Sorted(maps.Keys(s.state.Prepared)), Owned: slices.Clone(s.state.Owned),
		Epoch: s.state.Epoch, Frozen: s.state.Frozen != nil}
	for _, versions := range s.state.Versions {
		out.Versions += len(versions)
	}
	return out
}

// Err says whether two replicas of a group did different things at one index.
func (t *Trace) Err() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.err
}

func (t *Trace) start(name string, owned []arc) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.shards == nil {
		t.shards, t.at = map[string][]arc{}, map[position][]byte{}
	}
	t.shards[name] = owned
}

// applied records a log entry. Every replica applies it, and replays it after
// a restart: once is enough, but each time must be the same.
func (t *Trace) applied(e event) {
	data, err := json.Marshal(e)
	t.mu.Lock()
	defer t.mu.Unlock()
	where := position{e.Group, e.Index}
	first, seen := t.at[where]
	switch {
	case err != nil:
		t.err = cmp.Or(t.err, err)
	case !seen:
		t.at[where] = data
		t.events = append(t.events, e)
	case !bytes.Equal(first, data):
		t.err = cmp.Or(t.err, fmt.Errorf("group %s, index %d: %s, and then %s", e.Group, e.Index, first, data))
	}
}

func (t *Trace) read(e event) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.events = append(t.events, e)
}

// ordered puts each read straight after the entry it saw last, since a replica
// may answer after another has applied more.
func (t *Trace) ordered() []event {
	reads := map[position][]event{}
	var entries []event
	last := map[string][]uint64{} // the indexes recorded of each group, in order
	for _, e := range t.events {
		if e.Kind != "get" && e.Kind != "scan" {
			entries, last[e.Group] = append(entries, e), append(last[e.Group], e.Index)
		}
	}
	var out []event
	for _, e := range t.events {
		if e.Kind == "get" || e.Kind == "scan" {
			i, found := slices.BinarySearch(last[e.Group], e.Index)
			if !found {
				i--
			}
			where := position{group: e.Group} // index 0: before any entry
			if i >= 0 {
				where.index = last[e.Group][i]
			}
			reads[where] = append(reads[where], e)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(t.shards)) {
		out = append(out, reads[position{group: name}]...)
	}
	for _, e := range entries {
		out = append(append(out, e), reads[position{e.Group, e.Index}]...)
	}
	return out
}

// TLA renders the trace as the module Run, which spec/Trace.tla reads. Keys and
// values become numbers, and ranges of hashes and of keys become the sets of
// the keys that appear anywhere in the trace.
func (t *Trace) TLA() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	events := t.ordered()

	keys := map[string]int{}
	note := func(key string) { keys[key] = 0 }
	for _, e := range events {
		for _, w := range e.Command.Txn.Writes {
			note(w.Key)
		}
		for _, r := range e.Command.Txn.Reads {
			if r.single() {
				note(r.From)
			}
		}
		if e.Kind == "get" {
			note(e.Request.Key)
		}
	}
	names := slices.Sorted(maps.Keys(keys))
	for i, key := range names {
		keys[key] = i + 1
	}
	values := map[string]int{}
	value := func(v []byte) int {
		if _, ok := values[string(v)]; !ok {
			values[string(v)] = len(values) + 1
		}
		return values[string(v)]
	}

	set := func(items []string) string {
		slices.Sort(items)
		return "{" + strings.Join(slices.Compact(items), ", ") + "}"
	}
	where := func(holds func(key string) bool) string {
		var out []string
		for _, key := range names {
			if holds(key) {
				out = append(out, strconv.Itoa(keys[key]))
			}
		}
		return set(out)
	}
	in := func(arcs []arc) string {
		return where(func(key string) bool { return covers(arcs, ring.Hash(key)) })
	}
	moved := func(m move) string {
		return fmt.Sprintf("[epoch |-> %d, from |-> %q, to |-> %q, keys |-> %s]", m.Epoch, m.From, m.To, in(m.Arcs))
	}
	writes := func(ws []write) string {
		var out []string
		for _, w := range ws {
			out = append(out, fmt.Sprintf("[key |-> %d, val |-> %d, del |-> %s]", keys[w.Key], value(w.Value), truth(w.Delete)))
		}
		return set(out)
	}
	spans := func(rs []span) string {
		var out []string
		for _, r := range rs {
			out = append(out, fmt.Sprintf("[keys |-> %s, single |-> %s]",
				where(r.holds), truth(r.single())))
		}
		return set(out)
	}
	versions := func(of map[string][]version) string {
		var out []string
		for _, key := range slices.Sorted(maps.Keys(of)) {
			for _, v := range of[key] {
				// A key that nothing wrote or read in the trace cannot be moving.
				out = append(out, fmt.Sprintf("[key |-> %d, commit |-> %d, val |-> %d, del |-> %s]",
					keys[key], v.Commit, value(v.Value), truth(v.Deleted)))
			}
		}
		return set(out)
	}
	applied := func(e event) string {
		c := e.Command
		text := fmt.Sprintf("op |-> %q", c.Op)
		switch c.Op {
		case "prepare":
			p := c.Txn
			text += fmt.Sprintf(", p |-> [txn |-> %d, primary |-> %q, epoch |-> %d, at |-> %d, writes |-> %s, reads |-> %s]",
				p.Start, p.Primary, p.Epoch, e.Index, writes(p.Writes), spans(p.Reads))
		case "commit", "resolve":
			text += fmt.Sprintf(", txn |-> %d, commit |-> %d", c.Txn.Start, c.Commit)
		case "status":
			text += fmt.Sprintf(", txn |-> %d, lapsed |-> %s, at |-> %d", c.Txn.Start, truth(c.Lapsed), c.Txn.At)
		case "forget":
			text += fmt.Sprintf(", txn |-> %d", c.Txn.Start)
		default:
			text += ", move |-> " + moved(c.Move)
			if c.Op == "install" {
				text += fmt.Sprintf(", versions |-> %s, newest |-> %d", versions(c.Versions), c.Newest)
			}
		}
		var prepared []string
		for _, txn := range e.After.Prepared {
			prepared = append(prepared, strconv.FormatUint(txn, 10))
		}
		var conflict uint64
		if e.Outcome.Conflict != nil {
			conflict = e.Outcome.Conflict.Txn
		}
		return fmt.Sprintf("cmd |-> [%s], out |-> [ok |-> %s, moved |-> %s, conflict |-> %d, commit |-> %d, pending |-> %s],\n"+
			"    after |-> [prepared |-> %s, owned |-> %s, epoch |-> %d, frozen |-> %s, versions |-> %d]",
			text, truth(e.Outcome.OK), truth(e.Outcome.Moved), conflict, e.Outcome.Commit, truth(e.Outcome.Pending),
			set(prepared), in(e.After.Owned), e.After.Epoch, truth(e.After.Frozen), e.After.Versions)
	}

	var rows []string
	for _, e := range events {
		row := fmt.Sprintf("[kind |-> %q, shard |-> %q, ", e.Kind, e.Group)
		switch e.Kind {
		case "apply":
			row += applied(e)
		case "time":
			row += fmt.Sprintf("t |-> %d", e.Time)
		case "move":
			row += fmt.Sprintf("ok |-> %s, move |-> %s", truth(e.Outcome.OK), moved(e.Move))
		case "done":
			row += fmt.Sprintf("epoch |-> %d", e.Move.Epoch)
		case "get":
			var found []string
			if e.Reply.Found {
				found = []string{strconv.Itoa(value(e.Reply.Value))}
			}
			row += fmt.Sprintf("ts |-> %d, key |-> %d, val |-> %s", e.Request.At, keys[e.Request.Key], set(found))
		case "scan":
			var pairs []string
			for _, p := range e.Reply.Pairs {
				pairs = append(pairs, fmt.Sprintf("[key |-> %d, val |-> %d]", keys[p.Key], value(p.Value)))
			}
			row += fmt.Sprintf("ts |-> %d, epoch |-> %d, keys |-> %s, pairs |-> %s",
				e.Request.At, e.Request.Epoch, where(e.Request.Range.holds), set(pairs))
		}
		rows = append(rows, row+"]")
	}

	var shards, owned []string
	for _, name := range slices.Sorted(maps.Keys(t.shards)) {
		shards = append(shards, strconv.Quote(name))
		owned = append(owned, fmt.Sprintf("(%q :> %s)", name, in(t.shards[name])))
	}
	return fmt.Sprintf("---- MODULE Run ----\nEXTENDS Integers, TLC\n\nShards == %s\nKeys == %s\nOwned == %s\n\nEvents == <<\n%s\n>>\n====\n",
		set(shards), where(func(string) bool { return true }), strings.Join(owned, " @@ "), strings.Join(rows, ",\n"))
}

func truth(b bool) string {
	if b {
		return "TRUE"
	}
	return "FALSE"
}
