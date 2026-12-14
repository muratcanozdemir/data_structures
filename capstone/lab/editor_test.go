package lab

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"path/filepath"
	"slices"
	"testing"

	"github.com/muratcanozdemir/data_structures/capstone/editor"
	"github.com/muratcanozdemir/data_structures/capstone/vclock"
)

// The editor's servers pass edits on to each other and leave the text to the
// browsers. So what is asked of them is that an edit a server says it holds is
// never forgotten, that in the end all of them hold the same edits, and that
// they hand them out in an order a browser can apply.

// replica is what one browser has of the document.
type replica struct {
	ops   []editor.Op
	have  map[vclock.Dot]editor.Op
	clock vclock.Clock
	time  uint64       // Lamport
	known vclock.Clock // what a server last said it had
}

func (r *replica) add(op editor.Op) {
	r.ops = append(r.ops, op)
	r.have[vclock.Dot{Node: op.Replica, Counter: op.N}] = op
	r.clock[op.Replica] = op.N
	r.time = max(r.time, op.Time)
}

type editors struct {
	s        *sim
	nodes    map[string]*editor.Node
	stores   map[string]*editor.Store
	replicas []*replica
	said     map[string]vclock.Clock // what each server has claimed to hold
	wrong    string
}

// edit makes a random change: a character typed after another, or one deleted.
func (e *editors) edit(c int) {
	r := e.replicas[c]
	name := fmt.Sprint("c", c)
	var chars []vclock.Dot
	for _, op := range r.ops {
		if !op.Delete {
			chars = append(chars, vclock.Dot{Node: op.Replica, Counter: op.N})
		}
	}
	op := editor.Op{Replica: name, N: r.clock[name] + 1, Time: r.time + 1, Char: "x"}
	if len(chars) > 0 {
		ref := chars[e.s.rng.IntN(len(chars))]
		op.Ref = &ref
		if e.s.rng.IntN(4) == 0 {
			op.Delete, op.Char = true, ""
		}
	}
	r.add(op)
}

// exchange is one round between browser c and whichever server it reaches. A
// request with nothing to tell only asks.
func (e *editors) exchange(c int, tell bool) request {
	r := e.replicas[c]
	message := editor.Message{Clock: maps.Clone(r.clock), Ops: []editor.Op{}}
	var input any = Read{}
	if tell {
		input = Write{fmt.Sprint(r.clock)}
		for _, op := range r.ops {
			if !r.known.Covers(vclock.Dot{Node: op.Replica, Counter: op.N}) {
				message.Ops = append(message.Ops, op)
			}
		}
	}
	body, err := json.Marshal(message)
	if err != nil {
		e.s.t.Fatal(err)
	}
	header := http.Header{}
	header.Set("Content-Type", "application/json")
	return request{key: "doc", model: anything, input: input, method: http.MethodPost, path: "/docs/d",
		body: string(body), header: header,
		answer: func(status int, body string) (any, outcome) {
			if status != http.StatusOK {
				return nil, didNotHappen
			}
			var reply editor.Message
			if err := json.Unmarshal([]byte(body), &reply); err != nil {
				e.s.t.Error(err)
			}
			for _, op := range reply.Ops {
				switch {
				case op.N <= r.clock[op.Replica]:
				case op.N != r.clock[op.Replica]+1 || (op.Ref != nil && !r.clock.Covers(*op.Ref)):
					if e.wrong == "" {
						e.wrong = fmt.Sprintf("a browser was sent edit %d of %s before what it depends on", op.N, op.Replica)
					}
				default:
					r.add(op)
				}
			}
			r.known = reply.Clock
			to := e.s.clients[c].node
			if e.said[to] == nil {
				e.said[to] = vclock.Clock{}
			}
			e.said[to] = e.said[to].Merge(reply.Clock)
			return nil, happened
		}}
}

func (e *editors) start(s *sim, id string) node {
	if e.s != s { // a new run
		*e = editors{s: s, nodes: map[string]*editor.Node{}, stores: map[string]*editor.Store{},
			said: map[string]vclock.Clock{}}
		for range clientCount {
			e.replicas = append(e.replicas, &replica{have: map[vclock.Dot]editor.Op{}, clock: vclock.Clock{},
				known: vclock.Clock{}})
		}
	}
	store, err := editor.OpenOn(s.disks[id], filepath.Join(s.dir, id))
	if err != nil {
		return s.cannotStart(id, err)
	}
	peers := map[string]string{}
	for _, other := range s.ids {
		if other != id {
			peers[other] = "http://" + s.address(other)
		}
	}
	server := editor.NewNode(id, store, peers, editor.Options{Transport: s.transport(id), Seed: s.seed + 1})
	e.nodes[id], e.stores[id] = server, store
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		// Off the beat of the other timers, so that they do not race.
		server.Run(ctx, 5*tick+3*tick/20)
	}()
	return node{server.Handler(), func() error {
		stop()
		<-done
		return store.Close()
	}}
}

// check compares the servers with each other and with what they claimed.
func (e *editors) check(s *sim) string {
	if e.wrong != "" {
		return e.wrong
	}
	first, held := "", map[vclock.Dot]string{}
	for _, id := range s.ids {
		if id == s.lost {
			continue
		}
		reply, err := e.stores[id].Exchange("d", editor.Message{})
		if err != nil {
			return err.Error()
		}
		ops := map[vclock.Dot]string{}
		for _, op := range reply.Ops {
			data, _ := json.Marshal(op)
			ops[vclock.Dot{Node: op.Replica, Counter: op.N}] = string(data)
		}
		switch {
		case first == "":
			first, held = id, ops
		case !maps.Equal(held, ops):
			return fmt.Sprintf("%s holds %d edits and %s %d, or different ones", first, len(held), id, len(ops))
		}
	}
	// A server whose disk went bad may take with it what it had not passed on.
	for _, id := range slices.Sorted(maps.Keys(e.said)) {
		if id == s.lost {
			continue
		}
		for _, replica := range slices.Sorted(maps.Keys(e.said[id])) {
			for n := uint64(1); n <= e.said[id][replica]; n++ {
				if _, ok := held[vclock.Dot{Node: replica, Counter: n}]; !ok {
					return fmt.Sprintf("%s said it held edit %d of %s, which %s does not", id, n, replica, first)
				}
			}
		}
	}
	return ""
}

func editorSystem() system {
	e := &editors{}
	return system{
		name:     "editor",
		rots:     true,
		calls:    func(string) bool { return true },
		timesOut: true,
		start:    e.start,
		next: func(s *sim, c int) request {
			if s.rng.IntN(4) != 0 {
				e.edit(c)
			}
			return e.exchange(c, true)
		},
		// Only asks, so that what the servers end with is what they passed on
		// among themselves.
		final: func(*sim) []request { return []request{e.exchange(0, false)} },
		// Looked at while they still run.
		settled: e.check,
	}
}

func TestEditor(t *testing.T) {
	t.Parallel()
	run(t, editorSystem())
}
