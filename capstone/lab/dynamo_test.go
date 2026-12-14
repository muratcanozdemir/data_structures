package lab

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/muratcanozdemir/data_structures/capstone/dynamo"
)

// The leaderless store makes no claim to be linearizable: it stays writable on
// both sides of a split, so a read may miss a write. What it does claim is
// checked instead. Once the faults are mended, the replicas of a key hold the
// same; a value that was acknowledged is gone only if a later write had seen
// it; a value that such a write had seen stays gone; and a counter holds every
// acknowledged increment exactly once.

const contextHeader = "X-Context"

// written is one attempt to write or delete a key.
type written struct {
	key, value  string // no value: a delete
	saw         []*written
	acked, lost bool // lost: refused outright, so it never happened
}

type increment struct {
	key   string
	delta int
	acked bool
	lost  bool
}

type leaderless struct {
	s          *sim
	nodes      map[string]*dynamo.Node
	writes     []*written
	increments []*increment
	// What each client last learned of each key: the context to send with its
	// next write, and the writes that context stands for.
	known []map[string]session
}

type session struct {
	context string
	saw     []*written
}

var storeKeys, counterKeys = []string{"k0", "k1", "k2"}, []string{"c0", "c1"}

func (l *leaderless) start(s *sim, id string) node {
	if l.s != s { // a new run
		*l = leaderless{s: s, nodes: map[string]*dynamo.Node{}, known: make([]map[string]session, clientCount)}
		for c := range l.known {
			l.known[c] = map[string]session{}
		}
	}
	server, err := dynamo.Open(id, filepath.Join(s.dir, id), dynamo.Config{Nodes: s.addresses()},
		dynamo.Options{Transport: s.transport(id), Disk: s.disks[id], Seed: s.seed + 1,
			MemtableBytes: 1 << 10, // so that tables are written and compacted
			// Off the beat of the other timers, so that they do not race.
			GossipEvery: 5*tick + 3*tick/20, SyncEvery: 25*tick + 7*tick/20})
	if err != nil {
		return s.cannotStart(id, err)
	}
	l.nodes[id] = server
	return node{server.Handler(), server.Close}
}

// read returns a request for a key that remembers for client c what it saw.
func (l *leaderless) read(c int, key string) request {
	context := ""
	return request{key: "key/" + key, model: anything, input: Read{}, method: http.MethodGet, path: "/kv/" + key,
		heard: func(h http.Header) { context = h.Get(contextHeader) },
		answer: func(status int, body string) (any, outcome) {
			if status != http.StatusOK && status != http.StatusNotFound {
				return nil, didNotHappen
			}
			var reply struct{ Values [][]byte }
			if status == http.StatusOK {
				if err := json.Unmarshal([]byte(body), &reply); err != nil {
					l.s.t.Error(err)
				}
			}
			var saw []*written
			var values []string
			for _, v := range reply.Values {
				values = append(values, string(v))
				i := slices.IndexFunc(l.writes, func(w *written) bool { return w.value == string(v) })
				if i < 0 {
					l.s.t.Errorf("%s: read %q, which nobody wrote", l.s.system.name, v)
					continue
				}
				saw = append(saw, l.writes[i])
			}
			// A delete leaves nothing to see, but its context still covers it.
			// What it had seen is covered too, and no value says so.
			l.known[c][key] = session{context, saw}
			return strings.Join(values, ","), happened
		}}
}

// write stores or deletes a key, with what client c last learned of it.
func (l *leaderless) write(c int, key, value string, blind bool) request {
	method := http.MethodPut
	if value == "" {
		method = http.MethodDelete
	}
	var before session
	if !blind {
		before = l.known[c][key]
	}
	w := &written{key: key, value: value, saw: before.saw}
	l.writes = append(l.writes, w)
	header := http.Header{}
	header.Set(contextHeader, before.context)
	next := ""
	return request{key: "key/" + key, model: anything, input: Write{value}, method: method, path: "/kv/" + key,
		body: value, header: header,
		heard: func(h http.Header) { next = h.Get(contextHeader) },
		answer: func(status int, body string) (any, outcome) {
			switch {
			case status == http.StatusNoContent:
				w.acked = true
				// The context that comes back stands for what was sent, and
				// this write.
				l.known[c][key] = session{next, append(slices.Clip(before.saw), w)}
				return nil, happened
			case body == "": // connection refused
				w.lost = true
				return nil, didNotHappen
			}
			return nil, unknown
		}}
}

func (l *leaderless) add(key string, delta int) request {
	i := &increment{key: key, delta: delta}
	l.increments = append(l.increments, i)
	return request{key: "counter/" + key, model: anything, input: Write{fmt.Sprint(delta)}, method: http.MethodPost,
		path: "/counter/" + key, body: fmt.Sprint(delta),
		answer: func(status int, body string) (any, outcome) {
			switch {
			case status == http.StatusOK:
				i.acked = true
				return nil, happened
			case body == "":
				i.lost = true
				return nil, didNotHappen
			}
			return nil, unknown
		}}
}

func (l *leaderless) next(s *sim, c int) request {
	key := storeKeys[s.rng.IntN(len(storeKeys))]
	switch s.rng.IntN(10) {
	case 0, 1, 2:
		return l.read(c, key)
	case 3, 4, 5:
		return l.write(c, key, s.value(), false)
	case 6:
		return l.write(c, key, s.value(), true)
	case 7:
		return l.write(c, key, "", false)
	}
	return l.add(counterKeys[s.rng.IntN(len(counterKeys))], 1-2*s.rng.IntN(2))
}

// check compares the replicas with each other and with what was acknowledged.
func (l *leaderless) check(s *sim) string {
	holders := func(key string) []string {
		var out []string
		for _, id := range l.nodes[s.ids[0]].Replicas(key) {
			if s.nodes[id] != nil {
				out = append(out, id)
			}
		}
		return out
	}
	// Every replica that runs holds the same.
	agreed := func(key string) (values []string, total int64, wrong string) {
		first := ""
		for i, id := range holders(key) {
			record, err := l.nodes[id].Local(key)
			if err != nil {
				return nil, 0, err.Error()
			}
			var held []string
			for _, v := range record.Values() {
				held = append(held, string(v))
			}
			slices.Sort(held)
			var count int64
			if record.Counter != nil {
				count = record.Counter.Value()
			}
			state := fmt.Sprint(held, count)
			if i == 0 {
				first, values, total = state, held, count
			} else if state != first {
				return nil, 0, fmt.Sprintf("the replicas of %s differ: %s holds %s, %s holds %s",
					key, holders(key)[0], first, id, state)
			}
		}
		return values, total, ""
	}

	// gone holds the writes that another had seen, directly or through one
	// that it had seen, and whether that other was acknowledged.
	gone := map[*written]bool{}
	var cover func(w *written, acked bool)
	cover = func(w *written, acked bool) {
		for _, seen := range w.saw {
			if was, ok := gone[seen]; !ok || (acked && !was) {
				gone[seen] = acked
				cover(seen, acked)
			}
		}
	}
	for _, w := range l.writes {
		if !w.lost {
			cover(w, w.acked)
		}
	}
	for _, key := range storeKeys {
		values, _, wrong := agreed(key)
		if wrong != "" {
			return wrong
		}
		for _, w := range l.writes {
			if w.key != key || w.value == "" {
				continue
			}
			_, covered := gone[w]
			switch has := slices.Contains(values, w.value); {
			case w.acked && !covered && !has:
				return fmt.Sprintf("%s lost %s: it was acknowledged, no write had seen it, and %s holds %v",
					key, w.value, key, values)
			case gone[w] && has:
				return fmt.Sprintf("%s: %s is back, though an acknowledged write had seen it", key, w.value)
			}
		}
	}
	for _, key := range counterKeys {
		_, total, wrong := agreed(key)
		if wrong != "" {
			return wrong
		}
		var least, most int64
		for _, i := range l.increments {
			d := int64(i.delta)
			switch {
			case i.key != key || i.lost:
			case i.acked:
				least, most = least+d, most+d
			default:
				least, most = least+min(d, 0), most+max(d, 0)
			}
		}
		if total < least || total > most {
			return fmt.Sprintf("counter %s is %d, not between %d and %d", key, total, least, most)
		}
	}
	return ""
}

// leaderlessSystem: values read, written and deleted, and counters changed, on
// five nodes with three replicas of each key.
func leaderlessSystem() system {
	l := &leaderless{}
	return system{
		name:  "leaderless store",
		nodes: 5,
		rots:  true,
		// Its stand-ins are taken by whichever call fails first.
		timesOut: true,
		calls:    func(path string) bool { return strings.HasPrefix(path, "/internal/") },
		start:    l.start,
		next:     l.next,
		final: func(*sim) []request {
			var reads []request
			for _, key := range slices.Concat(storeKeys, counterKeys) {
				reads = append(reads, l.read(0, key))
			}
			return reads
		},
		// Hints for a node that will not return stay where they are.
		settled: func(s *sim) string {
			for _, id := range slices.Sorted(maps.Keys(l.nodes)) {
				if s.nodes[id] == nil {
					continue
				}
				if pending, _ := l.nodes[id].PendingHints(); pending > 0 && s.lost == "" {
					return fmt.Sprintf("%s still holds %d hints", id, pending)
				}
			}
			return l.check(s)
		},
	}
}

func TestLeaderlessStore(t *testing.T) {
	t.Parallel()
	run(t, leaderlessSystem())
}
