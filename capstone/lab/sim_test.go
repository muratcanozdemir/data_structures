package lab

import (
	"bytes"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

// Everything happens in a synctest bubble, where time is fake and Wait returns
// once every goroutine is stuck. The simulator is the only thing that delivers
// a message or starts a request, and it waits after each, so one seed gives one
// run.

const (
	tick        = 20 * time.Millisecond
	chaosTicks  = 600 // 12 simulated seconds
	clientCount = 4
	patience    = 100 // ticks a client waits before giving up
)

// node is one running server.
type node struct {
	handler http.Handler
	close   func() error
}

type message struct {
	from, to, path string
	body           []byte
	due            int
}

// request is what a client wants done, and how to read the reply.
type request struct {
	key                string
	model              Model
	input              any
	method, path, body string
	// answer interprets a reply: the Output to record, and whether the
	// operation happened, did not, or may have.
	answer func(status int, body string) (output any, outcome outcome)
}

type outcome int

const (
	happened outcome = iota
	didNotHappen
	unknown
)

type client struct {
	pending *request
	call    int64
	since   int // tick
	hops    int
	reply   chan *httptest.ResponseRecorder
	// what a system's request generator wants remembered
	token    uint64
	sequence int
}

type system struct {
	name  string
	start func(s *sim, id string) node
	next  func(s *sim, c int) request
	// final returns reads that show the end state of everything.
	final func(s *sim) []request
}

type sim struct {
	t       *testing.T
	system  system
	seed    uint64
	rng     *rand.Rand
	dir     string
	ids     []string
	nodes   map[string]*node // nil while down
	cut     map[[2]string]bool
	loss    float64
	mu      sync.Mutex
	outbox  []message
	network []message
	now     int   // ticks
	events  int64 // orders calls and returns
	clients []client
	history map[string][]Op // by model, then checked by key
	models  map[string]Model
	values  int
	trace   []string
}

func (s *sim) address(id string) string { return id + ".lab:1" }

func (s *sim) addresses() map[string]string {
	out := map[string]string{}
	for _, id := range s.ids {
		out[id] = s.address(id)
	}
	return out
}

// value returns something never written before, so a read names its write.
func (s *sim) value() string {
	s.values++
	return fmt.Sprintf("v%d", s.values)
}

type transport struct {
	s    *sim
	from string
}

// RoundTrip takes a message off a node. Servers ignore the reply.
func (t transport) RoundTrip(r *http.Request) (*http.Response, error) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return nil, err
	}
	t.s.mu.Lock()
	defer t.s.mu.Unlock()
	to := strings.TrimSuffix(r.URL.Host, ".lab:1")
	t.s.outbox = append(t.s.outbox, message{from: t.from, to: to, path: r.URL.Path, body: body})
	return &http.Response{StatusCode: http.StatusNoContent, Body: http.NoBody}, nil
}

func (s *sim) note(format string, args ...any) {
	s.trace = append(s.trace, fmt.Sprintf("tick %4d  ", s.now)+fmt.Sprintf(format, args...))
}

// settle waits for the servers to go quiet, then puts what they sent on the
// network. Senders run concurrently, so the batch is sorted; each link keeps
// its own order.
func (s *sim) settle() {
	synctest.Wait()
	s.mu.Lock()
	batch := s.outbox
	s.outbox = nil
	s.mu.Unlock()
	slices.SortStableFunc(batch, func(a, b message) int {
		return strings.Compare(a.from+a.to+a.path, b.from+b.to+b.path)
	})
	for _, m := range batch {
		if s.rng.Float64() < s.loss {
			continue
		}
		m.due = s.now + 1
		if s.rng.IntN(20) == 0 {
			m.due += s.rng.IntN(20) // a straggler, overtaken by later ones
		}
		s.network = append(s.network, m)
	}
}

func (s *sim) deliver() {
	var later []message
	due := s.network
	s.network = nil
	for _, m := range due {
		switch {
		case m.due > s.now:
			later = append(later, m)
		case s.nodes[m.to] != nil && !s.cut[[2]string{m.from, m.to}]:
			r := httptest.NewRequest(http.MethodPost, "http://"+s.address(m.to)+m.path, bytes.NewReader(m.body))
			s.nodes[m.to].handler.ServeHTTP(httptest.NewRecorder(), r)
			s.settle()
		}
	}
	s.network = append(later, s.network...)
}

// pass lets one tick of fake time go by. Servers keep time on whole ticks and
// the simulator acts halfway between, so the two never coincide.
func (s *sim) pass() {
	time.Sleep(tick)
	s.now++
	s.settle()
}

func (s *sim) start(id string) {
	n := s.system.start(s, id)
	s.nodes[id] = &n
	s.settle()
}

func (s *sim) stop(id string) {
	if err := s.nodes[id].close(); err != nil {
		s.t.Fatal(err)
	}
	s.nodes[id] = nil
	s.settle()
}

// fault breaks or mends something.
func (s *sim) fault() {
	id := s.ids[s.rng.IntN(len(s.ids))]
	down := slices.IndexFunc(s.ids, func(id string) bool { return s.nodes[id] == nil })
	switch s.rng.IntN(7) {
	case 0, 1: // cut one node off from the others; clients still reach it
		clear(s.cut)
		for _, other := range s.ids {
			if other != id {
				s.cut[[2]string{id, other}], s.cut[[2]string{other, id}] = true, true
			}
		}
		s.note("isolate %s", id)
	case 2:
		clear(s.cut)
		s.loss = 0
		s.note("heal")
	case 3:
		if down < 0 {
			s.note("crash %s", id)
			s.stop(id)
		}
	case 4, 6: // twice as likely as a crash, or little gets done
		if down >= 0 {
			s.note("restart %s", s.ids[down])
			time.Sleep(tick / 2) // restarted servers keep time on whole ticks too
			s.start(s.ids[down])
			time.Sleep(tick / 2)
			s.now++
		}
	case 5:
		s.loss = s.rng.Float64() * 0.2
		s.note("lose %.0f%% of messages", s.loss*100)
	}
}

// send puts the client's pending request to a node.
func (s *sim) send(c int, to string) {
	p := s.clients[c].pending
	reply := make(chan *httptest.ResponseRecorder, 1)
	s.clients[c].reply = reply
	if s.nodes[to] == nil { // connection refused: nothing was received
		w := httptest.NewRecorder()
		w.WriteHeader(http.StatusServiceUnavailable)
		reply <- w
		return
	}
	handler := s.nodes[to].handler
	r := httptest.NewRequest(p.method, "http://"+s.address(to)+p.path, strings.NewReader(p.body))
	go func() {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		reply <- w
	}()
	s.settle()
}

func (s *sim) issue(c int, p request) {
	s.events++
	s.clients[c].pending, s.clients[c].call, s.clients[c].since, s.clients[c].hops = &p, s.events, s.now, 0
	to := s.ids[s.rng.IntN(len(s.ids))]
	s.note("client %d -> %s  %s %v", c, to, p.key, describe(p.input))
	s.send(c, to)
}

// collect handles the replies that have arrived, following redirects.
func (s *sim) collect() {
	for c := range s.clients {
		for s.clients[c].pending != nil {
			p := s.clients[c].pending
			var w *httptest.ResponseRecorder
			select {
			case w = <-s.clients[c].reply:
			default:
			}
			if w == nil {
				if s.now-s.clients[c].since >= patience {
					s.note("client %d gives up", c)
					s.record(c, nil, unknown)
				}
				break
			}
			if w.Code == http.StatusTemporaryRedirect {
				host, _, _ := strings.Cut(strings.TrimPrefix(w.Header().Get("Location"), "http://"), ".lab:1")
				if s.clients[c].hops++; s.clients[c].hops <= 3 {
					s.send(c, host)
					continue
				}
				s.clients[c].pending = nil // only redirected, so never carried out
				break
			}
			output, result := p.answer(w.Code, w.Body.String())
			s.note("client %d <- %d %s", c, w.Code, strings.TrimSpace(w.Body.String()))
			s.record(c, output, result)
		}
	}
}

// record adds the client's finished request to the history. A read that got no
// answer says nothing about the system, so it is left out.
func (s *sim) record(c int, output any, result outcome) {
	p := s.clients[c].pending
	s.clients[c].pending = nil
	reads := false
	switch p.input.(type) {
	case Read, ReadLog:
		reads = true
	}
	if result == didNotHappen || (result == unknown && reads) {
		return
	}
	s.events++
	name := object(p.key)
	s.models[name] = p.model
	s.history[name] = append(s.history[name], Op{Client: c, Key: p.key, Input: p.input, Output: output,
		Call: s.clients[c].call, Return: s.events, Unknown: result == unknown})
}

// object names the kind of thing a key refers to, each with its own model.
func object(key string) string {
	name, _, _ := strings.Cut(key, "/")
	return name
}

func describe(input any) string {
	return strings.TrimPrefix(fmt.Sprintf("%T%v", input, input), "lab.")
}

// simulate runs one system under faults and returns what happened.
func simulate(t *testing.T, sys system, seed uint64) (s *sim) {
	synctest.Test(t, func(t *testing.T) {
		s = &sim{t: t, system: sys, seed: seed, rng: rand.New(rand.NewPCG(seed, 17)), dir: t.TempDir(),
			ids: []string{"n1", "n2", "n3"}, nodes: map[string]*node{}, cut: map[[2]string]bool{},
			clients: make([]client, clientCount), history: map[string][]Op{}, models: map[string]Model{}}
		for _, id := range s.ids {
			s.start(id)
		}
		time.Sleep(tick / 2)
		for range 50 { // let a leader emerge
			s.deliver()
			s.pass()
		}
		for step := range chaosTicks {
			if step%40 == 39 {
				s.fault()
			}
			for c := range s.clients {
				if s.clients[c].pending == nil && s.rng.IntN(8) == 0 {
					s.issue(c, sys.next(s, c))
				}
			}
			s.deliver()
			s.collect()
			s.pass()
		}

		// Mend everything, let requests finish or time out, and read the result.
		clear(s.cut)
		s.loss = 0
		s.note("mend all")
		for _, id := range s.ids {
			if s.nodes[id] == nil {
				time.Sleep(tick / 2)
				s.start(id)
				time.Sleep(tick / 2)
				s.now++
			}
		}
		drain := func(ticks int) {
			for range ticks {
				s.deliver()
				s.collect()
				s.pass()
			}
		}
		drain(400) // longer than any request waits
		for _, read := range sys.final(s) {
			for try := 0; ; try++ {
				before := len(s.history[object(read.key)])
				s.issue(0, read)
				for s.clients[0].pending != nil {
					drain(1)
				}
				if len(s.history[object(read.key)]) > before {
					break
				}
				if try == 20 {
					t.Errorf("%s, seed %d did not recover: cannot read %s", sys.name, seed, read.key)
					if *printTrace {
						t.Log("\n" + strings.Join(s.trace, "\n"))
					}
					break
				}
				drain(10)
			}
		}
		drain(400)
		for _, id := range s.ids {
			s.stop(id)
		}
		time.Sleep(time.Minute) // let abandoned requests time out
	})
	return s
}

// verify fails the test with the shortest useful account of a violation.
func (s *sim) verify(t *testing.T) {
	t.Helper()
	var names []string
	for name := range s.history {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		bad, ok := Check(s.models[name], s.history[name])
		if ok {
			continue
		}
		// Cut the history at each reply in turn to find the first that no
		// order can explain, and show what led up to it.
		slices.SortFunc(bad, func(a, b Op) int { return int(a.Return - b.Return) })
		end := len(bad)
		for n := range bad {
			if _, ok := Check(s.models[name], upTo(bad, bad[n].Return)); !ok {
				end = n + 1
				break
			}
		}
		var report strings.Builder
		fmt.Fprintf(&report, "%s, seed %d: no order of the operations on %q explains the last of these\n",
			s.system.name, s.seed, bad[0].Key)
		for _, op := range bad[max(0, end-8):end] {
			answer := fmt.Sprintf("%d  %v", op.Return, op.Output)
			if op.Unknown {
				answer = "?  no reply"
			}
			fmt.Fprintf(&report, "  client %d  %4d..%s  <- %s\n", op.Client, op.Call, answer, describe(op.Input))
		}
		fmt.Fprintf(&report, "replay with: go test ./lab -run %s -args -seed=%d -trace", t.Name(), s.seed)
		if *printTrace {
			report.WriteString("\n" + strings.Join(s.trace, "\n"))
		}
		t.Error(report.String())
		return
	}
}

func (s *sim) operations() (known, lost int) {
	for _, ops := range s.history {
		for _, op := range ops {
			if op.Unknown {
				lost++
			} else {
				known++
			}
		}
	}
	return known, lost
}

// upTo is the history as it stood at the given moment.
func upTo(history []Op, now int64) []Op {
	var out []Op
	for _, op := range history {
		if op.Call < now {
			op.Unknown = op.Unknown || op.Return > now
			out = append(out, op)
		}
	}
	return out
}
