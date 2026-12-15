package lab

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io"
	"maps"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/disk"
	"github.com/muratcanozdemir/data_structures/capstone/distsql"
	"github.com/muratcanozdemir/data_structures/capstone/record"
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

// answered is one node's reply to a request sent to every node.
type answered struct {
	node string
	life int
	w    *httptest.ResponseRecorder
}

// node is one running server.
type node struct {
	handler http.Handler
	close   func() error
}

type message struct {
	from, to, path string
	method, query  string
	header         http.Header
	body           []byte
	due            int
	reply          chan answer // set for a call that waits for its answer
	response       *answer     // set on the way back
	gaveUp         bool        // the response is only the caller's timeout
	sent           int         // when the call was made, in ticks
	by             string      // the node that made the call
}

type answer struct {
	status   int
	body     []byte
	location string // of a redirect
	err      error
}

// request is what a client wants done, and how to read the reply.
type request struct {
	key                string
	model              Model
	input              any
	method, path, body string
	header             http.Header
	// heard, if set, is given the headers of each reply.
	heard func(http.Header)
	// then, if set, makes this a conversation: it returns the next request to
	// send to the same node, or nil when answer should judge this reply.
	then func(status int, body string) *request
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
	node    string // where the request went
	life    int    // which incarnation of it
	reply   chan *httptest.ResponseRecorder
	replies chan answered  // instead, for a request sent to every node
	tally   map[string]int // how many nodes gave each reply
	// what a system's request generator wants remembered
	token    uint64
	sequence int
}

type system struct {
	name  string
	start func(s *sim, id string) node
	next  func(s *sim, c int) request
	// nodes is how many servers to run, if not three.
	nodes int
	// front, if set, is how many of them, the first, clients send to.
	front int
	// catchUp is how many ticks more than usual the servers may need, once all
	// is mended, to finish work queued in the meantime.
	catchUp int
	// calls, if set, names the paths whose callers wait for an answer.
	calls func(path string) bool
	// timesOut makes the simulator end a call whose request or answer is lost.
	// Left to the callers' own timers, calls begun at one instant would give up
	// at one instant and race.
	timesOut bool
	// punctual keeps any message from being overtaken.
	punctual bool
	// matching, if set, makes clients send each request to every node and
	// believe a reply only once this many have given it.
	matching int
	// fault, if set, breaks or mends something in place of the usual faults.
	fault func(s *sim)
	// least is how many operations a run must see answered, if not 20.
	least int
	// unmended ends the run with the network still broken.
	unmended bool
	// ticks of chaos, if the default is too few for slow requests.
	ticks int
	// setup, if set, runs before any fault.
	setup func(s *sim) []request
	// rots lets a bit of one node's disk go bad.
	rots bool
	// clocks also pauses nodes and makes their clocks run at different rates.
	clocks bool
	// settled, if set, looks at the servers once all is mended, for work that
	// should have been finished.
	settled func(s *sim) string
	// check, if set, looks for wrongs that no model covers.
	check func(s *sim) string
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
	lives   map[string]int   // how often each has been stopped
	disks   map[string]*disk.Mem
	failing []failure       // nodes whose power has gone during this event
	halting []string        // nodes that gave up on their disks during this event
	sick    map[string]bool // nodes whose disks have failed or filled
	wakes   []wake          // callers that a commit has freed, not yet let go
	rotten  string          // the node with a damaged disk, if any
	lost    string          // the same, once it has refused to start
	serving []call
	cut     map[[2]string]bool
	loss    float64
	mu      sync.Mutex
	outbox  []message
	network []message
	now     int // ticks
	began   time.Time
	events  int64 // orders calls and returns
	clients []client
	history map[string][]Op // by model, then checked by key
	models  map[string]Model
	values  int
	timers  map[string]timer    // each node's monotonic clock
	paused  map[string]bool     // nodes that are not running
	held    map[string][]func() // client requests waiting for a paused node
	trace   []string
	// the replica sets the administrator of a HotStuff store has asked for,
	// one an epoch, and the change that asks for the last
	sets   [][]string
	change []byte
	// what distributed SQL's shards did, to check against its specification
	recorded *distsql.Trace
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

// call is a request one node is handling for another.
type call struct {
	m    message
	life int // of the node handling it
	done chan answer
}

type transport struct {
	s    *sim
	from string
	life int
}

func (s *sim) transport(id string) transport { return transport{s, id, s.lives[id]} }

// RoundTrip takes a message off a node. Consensus ignores replies, so its
// messages return at once; a shard call waits for the answer to cross back.
func (t transport) RoundTrip(r *http.Request) (*http.Response, error) {
	var body []byte
	if r.Body != nil {
		var err error
		if body, err = io.ReadAll(r.Body); err != nil {
			return nil, err
		}
	}
	m := message{from: t.from, to: strings.TrimSuffix(r.URL.Host, ".lab:1"), path: r.URL.Path, header: r.Header, body: body,
		method: r.Method, query: r.URL.RawQuery, by: t.from}
	if strings.HasPrefix(m.path, "/shard/") || (t.s.system.calls != nil && t.s.system.calls(m.path)) {
		m.reply = make(chan answer, 1)
	}
	t.s.mu.Lock()
	alive := t.s.lives[t.from] == t.life // a crashed node says nothing more
	if alive {
		t.s.outbox = append(t.s.outbox, m)
	}
	t.s.mu.Unlock()
	switch {
	case !alive:
		return nil, errors.New("this node has crashed")
	case m.reply == nil:
		return &http.Response{StatusCode: http.StatusNoContent, Body: http.NoBody}, nil
	}
	select {
	case a := <-m.reply:
		if a.err != nil {
			return nil, a.err
		}
		header := http.Header{}
		if a.location != "" {
			header.Set("Location", a.location)
		}
		return &http.Response{StatusCode: a.status, Header: header, Body: io.NopCloser(bytes.NewReader(a.body))}, nil
	case <-r.Context().Done():
		return nil, r.Context().Err()
	}
}

func (s *sim) note(format string, args ...any) {
	// An error may name a file, under a directory that differs between runs.
	line := strings.ReplaceAll(fmt.Sprintf(format, args...), s.dir, "")
	s.trace = append(s.trace, fmt.Sprintf("tick %4d  ", s.now)+line)
}

// wake is a caller of a node's Raft host, waiting to be let go.
type wake struct {
	node string
	run  func()
}

func (s *sim) waker(id string) func(func()) {
	return func(run func()) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.wakes = append(s.wakes, wake{id, run})
	}
}

// release lets the freed callers go one at a time, each running until it is
// stuck again, so that what they do next happens in a set order: by node, then
// as each node's log has them.
func (s *sim) release() {
	for {
		synctest.Wait()
		s.mu.Lock()
		if len(s.wakes) == 0 {
			s.mu.Unlock()
			return
		}
		slices.SortStableFunc(s.wakes, func(a, b wake) int { return strings.Compare(a.node, b.node) })
		next := s.wakes[0]
		s.wakes = s.wakes[1:]
		s.mu.Unlock()
		next.run()
		time.Sleep(time.Nanosecond) // so that no two set timeouts that race
	}
}

// settle waits for the servers to go quiet, then puts what they sent on the
// network. Senders run concurrently, so the batch is sorted. Raft messages keep
// the order of their link; calls are told apart by their contents.
func (s *sim) settle() {
	s.release()
	s.bury()
	s.mu.Lock()
	batch := s.outbox
	s.outbox = nil
	s.mu.Unlock()
	for i := range batch { // calls made since the last look, so at this tick
		batch[i].sent = s.now
	}
	waiting := s.serving[:0]
	for _, c := range s.serving {
		if s.lives[c.m.to] != c.life { // the connection died with the node
			batch = append(batch, message{from: c.m.to, to: c.m.from, path: c.m.path, reply: c.m.reply, by: c.m.by,
				response: &answer{err: syscall.ECONNRESET}, sent: c.m.sent})
			continue
		}
		select {
		case a := <-c.done:
			batch = append(batch, message{from: c.m.to, to: c.m.from, path: c.m.path, reply: c.m.reply, by: c.m.by, response: &a, sent: c.m.sent})
		default:
			waiting = append(waiting, c)
		}
	}
	s.serving = waiting
	slices.SortStableFunc(batch, func(a, b message) int {
		order := strings.Compare(a.from+a.to+a.path, b.from+b.to+b.path)
		if order == 0 && a.reply != nil && b.reply != nil && a.response == nil && b.response == nil {
			order = bytes.Compare(a.body, b.body)
		}
		return order
	})
	for _, m := range batch {
		local := m.from == m.to // a node's calls to itself are never lost
		if !local && s.rng.Float64() < s.loss {
			s.giveUp(m)
			continue
		}
		m.due = s.now + 1
		if !local && !s.system.punctual && s.rng.IntN(20) == 0 {
			m.due += s.rng.IntN(20) // a straggler, overtaken by later ones
		}
		s.network = append(s.network, m)
	}
}

// giveUp arranges for the caller of a lost message to hear that it timed out,
// well before its own timer, which is 50 ticks, would have said so.
func (s *sim) giveUp(m message) {
	if m.reply != nil && s.system.timesOut {
		m.due, m.gaveUp, m.response = max(s.now+1, m.sent+45), true, &answer{err: syscall.ETIMEDOUT}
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
			continue
		case m.gaveUp:
			m.reply <- *m.response
		case s.cut[[2]string{m.from, m.to}]:
			s.giveUp(m)
			continue
		case s.paused[m.from] || s.paused[m.to]: // held until it runs again
			later = append(later, m)
			continue
		case m.response != nil:
			m.reply <- *m.response // nobody may be waiting any more
		case s.nodes[m.to] == nil:
			if m.reply != nil {
				m.reply <- answer{err: syscall.ECONNREFUSED}
			}
		default:
			s.handle(m)
		}
		s.nudge()
	}
	s.network = append(later, s.network...)
}

func (s *sim) handle(m message) {
	target := "http://" + s.address(m.to) + m.path
	if m.query != "" {
		target += "?" + m.query
	}
	r := httptest.NewRequest(m.method, target, bytes.NewReader(m.body))
	maps.Copy(r.Header, m.header)
	handler, w := s.nodes[m.to].handler, httptest.NewRecorder()
	if m.reply == nil {
		handler.ServeHTTP(w, r)
		return
	}
	done := make(chan answer, 1)
	s.serving = append(s.serving, call{m, s.lives[m.to], done})
	go func() {
		handler.ServeHTTP(w, r)
		done <- answer{status: w.Code, body: w.Body.Bytes(), location: w.Header().Get("Location")}
	}()
}

// nudge moves the clock a hair after each event, so that no two of the timeouts
// they start can expire at the same instant and race, then collects the result.
func (s *sim) nudge() {
	time.Sleep(time.Nanosecond)
	s.settle()
}

// pass lets one tick of fake time go by. Servers keep time on whole ticks and
// the simulator acts between them, so the two never coincide. Where between
// them differs from tick to tick: with the same place every time, a timeout
// begun in one tick and a shorter one begun later could expire together.
func (s *sim) pass() {
	s.now++
	offset := tick/4 + time.Duration(s.now%1024)*8*time.Microsecond
	time.Sleep(time.Until(s.began.Add(time.Duration(s.now)*tick + offset)))
	s.settle()
}

// cannotStart deals with a node that could not open what it had saved. It stays
// down. Unless its disk was damaged and it says so, that fails the test.
func (s *sim) cannotStart(id string, err error) node {
	if id == s.rotten && errors.Is(err, record.ErrCorrupt) { // as it should
		s.lost = id
		s.note("%s refuses to start", id)
		return node{}
	}
	if injected(err) { // it can be started again once its disk answers
		s.note("%s cannot start: %v", id, err)
		return node{}
	}
	s.note("%s cannot start: %v", id, err)
	s.t.Errorf("%s, seed %d: %s cannot start: %v\nreplay with: -args -seed=%d -trace",
		s.system.name, s.seed, id, err, s.seed)
	return node{}
}

// start opens a node on a tick boundary, where its own timers will then fire.
func (s *sim) start(id string) {
	if s.disks[id] == nil {
		s.disks[id] = disk.NewMem()
		if err := s.disks[id].MkdirAll(s.dir); err != nil {
			s.t.Fatal(err)
		}
	}
	s.now++
	time.Sleep(time.Until(s.began.Add(time.Duration(s.now) * tick)))
	s.startClock(id)
	if n := s.system.start(s, id); n.handler != nil {
		s.nodes[id] = &n
	}
	s.pass()
}

func (s *sim) stop(id string) {
	s.mu.Lock()
	s.lives[id]++ // from here on it is cut off from everyone
	delete(s.paused, id)
	delete(s.held, id)
	s.mu.Unlock()
	s.disks[id].After(0, nil) // any power cut still to come no longer will
	s.mend(id)
	s.abandon(id)
	if err := s.nodes[id].close(); err != nil {
		s.t.Fatal(err)
	}
	s.nodes[id] = nil
	s.settle()
}

// abandon fails the calls a stopped node was waiting on, one at a time and in a
// set order. Closing the node waits for them, and nothing else would answer
// while the simulator does: the clock would run on until their own timers
// expired, on every node at once, and what followed would be a race.
func (s *sim) abandon(id string) {
	synctest.Wait()
	var calls []message
	take := func(m message) bool {
		if m.by != id || m.reply == nil {
			return false
		}
		calls = append(calls, m)
		return true
	}
	s.mu.Lock()
	s.outbox = slices.DeleteFunc(s.outbox, take)
	s.mu.Unlock()
	s.network = slices.DeleteFunc(s.network, take)
	s.serving = slices.DeleteFunc(s.serving, func(c call) bool { return take(c.m) })
	slices.SortStableFunc(calls, func(a, b message) int {
		return cmp.Or(strings.Compare(a.from+a.to+a.path+a.query, b.from+b.to+b.path+b.query), bytes.Compare(a.body, b.body))
	})
	for _, m := range calls {
		m.reply <- answer{err: syscall.ECONNRESET}
		synctest.Wait()
		time.Sleep(time.Nanosecond)
	}
}

// failure is a node that lost power in the middle of writing, and its disk as
// the cut left it.
type failure struct {
	id    string
	after *disk.Mem
}

// powerOff cuts a node's power as things stand. Whatever it does from now on,
// writing included, is lost: it says nothing more and its disk is what survived.
func (s *sim) powerOff(id string, after *disk.Mem) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lives[id]++
	s.disks[id] = after
}

// bury stops the nodes that lost power. Such a node runs on until the servers
// go quiet, writing to a disk already thrown away, so everything it sent in the
// meantime is discarded. That includes what it sent before the cut, which the
// network might have lost anyway, and keeps the run independent of the order in
// which its goroutines ran.
func (s *sim) bury() {
	s.mu.Lock()
	failing := s.failing
	s.failing = nil
	halting := s.halting
	s.halting = nil
	s.mu.Unlock()
	// A node that gave up on its disk exits, as the panic would have made it:
	// the machine stays up, so what was written but not synced can still be read.
	slices.Sort(halting)
	for _, id := range slices.Compact(halting) {
		if s.nodes[id] != nil {
			s.note("%s gives up on its disk", id)
			s.mu.Lock()
			s.outbox = slices.DeleteFunc(s.outbox, func(m message) bool { return m.from == id && m.reply == nil })
			s.mu.Unlock()
			s.stop(id)
		}
	}
	slices.SortFunc(failing, func(a, b failure) int { return strings.Compare(a.id, b.id) })
	for _, f := range failing {
		s.powerOff(f.id, f.after)
		s.mu.Lock()
		s.outbox = slices.DeleteFunc(s.outbox, func(m message) bool { return m.from == f.id && m.reply == nil })
		s.mu.Unlock()
	}
	for _, f := range failing {
		if s.nodes[f.id] != nil {
			s.note("%s is without power", f.id)
			s.stop(f.id)
		}
	}
}

// failPower cuts a node's power after a few more writes to its disk, so that it
// can strike between any two steps of saving something.
func (s *sim) failPower(id string) {
	writes := s.rng.IntN(12)
	rng := rand.New(rand.NewPCG(s.seed, s.rng.Uint64()))
	if writes == 0 {
		s.note("cut the power of %s", id)
		s.powerOff(id, s.disks[id].Cut(rng))
		s.stop(id)
		return
	}
	s.note("cut the power of %s after %d more writes", id, writes)
	d := s.disks[id]
	d.After(writes, func() {
		f := failure{id, d.Cut(rng)}
		s.mu.Lock()
		defer s.mu.Unlock()
		s.failing = append(s.failing, f)
	})
}

// blackout cuts the power of every node at once, so that no other copy makes up
// for what one of them had not synced. Then the power comes back.
func (s *sim) blackout() {
	var up []string
	for _, id := range s.ids {
		if s.nodes[id] != nil {
			up = append(up, id)
			s.powerOff(id, s.disks[id].Cut(rand.New(rand.NewPCG(s.seed, s.rng.Uint64()))))
		}
	}
	for _, id := range up {
		s.stop(id)
	}
	for _, id := range s.ids {
		s.start(id)
	}
}

// rot damages the disk of a node that is down, stopping one if all are up. Only
// one node of a run is treated so, since a majority must be left.
func (s *sim) rot(id string, down int) {
	if !s.system.rots || s.rotten != "" {
		return
	}
	if down >= 0 {
		id = s.ids[down]
	} else {
		s.note("crash %s", id)
		s.stop(id)
	}
	rng := rand.New(rand.NewPCG(s.seed, s.rng.Uint64()))
	if file := s.disks[id].Rot(rng); file != "" {
		s.rotten = id
		s.note("a bit goes bad in %s of %s", strings.TrimPrefix(file, s.dir+"/"), id)
	}
}

// halt is what a node is given to call when it cannot go on.
func (s *sim) halt(id string) func(error) {
	return func(error) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.halting = append(s.halting, id)
	}
}

// injected reports whether err is one of the disk faults made up here.
func injected(err error) bool {
	return errors.Is(err, syscall.EIO) || errors.Is(err, syscall.ENOSPC)
}

// failDisk makes a node's disk refuse something soon: a write or a sync a few
// changes from now, or a read.
func (s *sim) failDisk(id string) {
	d := s.disks[id]
	s.sick[id] = true
	if s.rng.IntN(4) == 0 {
		n := 1 + s.rng.IntN(4)
		s.note("read %d of %s's disk will fail", n, id)
		d.FailRead(n, syscall.EIO, nil)
		return
	}
	n := 1 + s.rng.IntN(12)
	s.note("change %d to %s's disk will fail", n, id)
	d.Fail(n, syscall.EIO, nil)
}

// fillDisk leaves a node's disk with no space.
func (s *sim) fillDisk(id string) {
	s.sick[id] = true
	s.note("the disk of %s is full", id)
	s.disks[id].SetFull(true)
}

// mend ends the troubles of a node's disk.
func (s *sim) mend(id string) {
	s.disks[id].Fail(0, nil, nil)
	s.disks[id].FailRead(0, nil, nil)
	s.disks[id].SetFull(false)
}

// restartSick restarts a node that has had trouble with its disk, as an
// operator would: it may be refusing all writes for as long as it runs.
func (s *sim) restartSick() {
	for _, id := range s.ids {
		if s.sick[id] && s.nodes[id] != nil {
			delete(s.sick, id)
			s.note("restart %s, whose disk gave trouble", id)
			s.stop(id)
			s.start(id)
			return
		}
	}
}

// fault breaks or mends something.
func (s *sim) fault() {
	id := s.ids[s.rng.IntN(len(s.ids))]
	down := slices.IndexFunc(s.ids, func(id string) bool { return s.nodes[id] == nil })
	back := slices.IndexFunc(s.ids, func(id string) bool { return s.nodes[id] == nil && id != s.lost })
	switch s.rng.IntN(14) {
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
		for _, id := range s.ids {
			s.mend(id)
		}
		s.note("heal")
	case 3:
		if down < 0 {
			s.note("crash %s", id)
			s.stop(id)
		}
	case 7:
		if down < 0 {
			s.failPower(id)
		}
	case 8:
		s.note("power fails everywhere")
		s.blackout()
	case 4, 6, 9: // likelier than a crash, or little gets done
		if back >= 0 {
			s.note("restart %s", s.ids[back])
			s.start(s.ids[back])
		} else {
			s.restartSick()
		}
	case 11, 12: // like a crash, only when all are up and well
		if down < 0 && len(s.sick) == 0 {
			s.failDisk(id)
		}
	case 13:
		if down < 0 && len(s.sick) == 0 {
			s.fillDisk(id)
		}
	case 10:
		s.rot(id, down)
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
	s.clients[c].node, s.clients[c].life = to, s.lives[to]
	if s.nodes[to] == nil { // connection refused: nothing was received
		w := httptest.NewRecorder()
		w.WriteHeader(http.StatusServiceUnavailable)
		reply <- w
		return
	}
	handler := s.nodes[to].handler
	r := httptest.NewRequest(p.method, "http://"+s.address(to)+p.path, strings.NewReader(p.body))
	maps.Copy(r.Header, p.header)
	serve := func() {
		go func() {
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, r)
			reply <- w
		}()
		s.nudge()
	}
	if s.paused[to] {
		s.held[to] = append(s.held[to], serve)
		return
	}
	serve()
}

func (s *sim) issue(c int, p request) {
	s.events++
	s.clients[c].pending, s.clients[c].call, s.clients[c].since, s.clients[c].hops = &p, s.events, s.now, 0
	if s.system.matching > 0 {
		s.note("client %d -> all  %s %v", c, p.key, describe(p.input))
		s.sendAll(c)
		return
	}
	to := s.ids[s.rng.IntN(cmp.Or(s.system.front, len(s.ids)))]
	s.note("client %d -> %s  %s %v", c, to, p.key, describe(p.input))
	s.send(c, to)
}

// sendAll puts the client's pending request to every node that is up.
func (s *sim) sendAll(c int) {
	p := s.clients[c].pending
	replies := make(chan answered, len(s.ids))
	s.clients[c].replies, s.clients[c].tally = replies, map[string]int{}
	for _, to := range s.ids {
		if s.nodes[to] == nil {
			continue
		}
		handler, life := s.nodes[to].handler, s.lives[to]
		r := httptest.NewRequest(p.method, "http://"+s.address(to)+p.path, strings.NewReader(p.body))
		go func() {
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, r)
			replies <- answered{to, life, w}
		}()
		s.nudge()
	}
}

// agreed counts the replies that have come in and returns one that enough
// nodes have given, if there is one.
func (s *sim) agreed(c int) *httptest.ResponseRecorder {
	for {
		select {
		case a := <-s.clients[c].replies:
			if s.lives[a.node] != a.life || a.w.Code != http.StatusOK {
				continue
			}
			key := a.w.Body.String()
			if s.clients[c].tally[key]++; s.clients[c].tally[key] >= s.system.matching {
				return a.w
			}
		default:
			return nil
		}
	}
}

// collect handles the replies that have arrived, following redirects.
func (s *sim) collect() {
	for c := range s.clients {
		for s.clients[c].pending != nil {
			p := s.clients[c].pending
			var w *httptest.ResponseRecorder
			if s.system.matching > 0 {
				w = s.agreed(c)
			} else {
				if !s.paused[s.clients[c].node] { // it can say nothing
					select {
					case w = <-s.clients[c].reply:
					default:
					}
				}
				if s.lives[s.clients[c].node] != s.clients[c].life {
					w = &httptest.ResponseRecorder{} // the connection died with the node
				}
			}
			if w == nil {
				if s.now-s.clients[c].since >= patience {
					s.note("client %d gives up", c)
					result := unknown
					if p.then != nil { // it never got as far as committing
						result = didNotHappen
					}
					s.record(c, nil, result)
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
			if p.heard != nil {
				p.heard(w.Header())
			}
			if p.then != nil {
				if next := p.then(w.Code, w.Body.String()); next != nil {
					node := s.clients[c].node
					s.note("client %d <- %d %s; %s %s", c, w.Code, strings.TrimSpace(w.Body.String()), next.path, next.body)
					s.clients[c].pending, s.clients[c].since, s.clients[c].hops = next, s.now, 0
					s.send(c, node)
					continue
				}
			}
			output, result := p.answer(w.Code, w.Body.String())
			// Go words a timed-out call one of two ways, depending on which of
			// two goroutines got there first.
			said, _, _ := strings.Cut(strings.TrimSpace(w.Body.String()), " (Client.Timeout")
			s.note("client %d <- %d %s", c, w.Code, said)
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
	case Read, ReadLog, Audit:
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
			nodes: map[string]*node{}, cut: map[[2]string]bool{},
			lives: map[string]int{}, disks: map[string]*disk.Mem{}, sick: map[string]bool{}, began: time.Now(),
			timers: map[string]timer{}, paused: map[string]bool{}, held: map[string][]func(){},
			clients: make([]client, clientCount), history: map[string][]Op{}, models: map[string]Model{}}
		for i := range cmp.Or(sys.nodes, 3) {
			s.ids = append(s.ids, fmt.Sprint("n", i+1))
		}
		for _, id := range s.ids {
			s.start(id)
		}
		for range 50 { // let a leader emerge
			s.deliver()
			s.pass()
		}
		if sys.setup != nil {
			for _, r := range sys.setup(s) {
				s.issue(0, r)
				for s.clients[0].pending != nil {
					s.deliver()
					s.collect()
					s.pass()
				}
			}
		}
		for step := range cmp.Or(sys.ticks, chaosTicks) {
			if step%40 == 39 {
				if sys.fault != nil {
					sys.fault(s)
				} else if sys.clocks {
					s.clockFault()
				} else {
					s.fault()
				}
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

		drain := func(ticks int) {
			for range ticks {
				s.deliver()
				s.collect()
				s.pass()
			}
		}
		stop := func() {
			for _, id := range s.ids {
				if s.nodes[id] != nil {
					s.stop(id)
				}
			}
			time.Sleep(time.Minute) // let abandoned requests time out
		}
		if sys.unmended {
			drain(400)
			stop()
			return
		}

		// Mend everything, let requests finish or time out, and read the result.
		clear(s.cut)
		s.loss = 0
		s.note("mend all")
		for _, id := range s.ids {
			s.setRate(id, 1)
			s.resume(id)
		}
		for _, id := range s.ids {
			s.disks[id].After(0, nil) // a power cut still to come would undo it
			s.mend(id)
		}
		s.bury()
		for _, id := range s.ids {
			if s.nodes[id] != nil && s.sick[id] {
				s.stop(id)
			}
		}
		for _, id := range s.ids {
			if s.nodes[id] == nil {
				s.start(id)
			}
		}
		drain(400 + sys.catchUp) // longer than any request waits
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
		var wrong string
		if sys.settled != nil {
			wrong = sys.settled(s)
		}
		stop()
		if sys.check != nil || wrong != "" {
			if sys.check != nil {
				wrong = cmp.Or(wrong, sys.check(s))
			}
			if wrong != "" {
				t.Errorf("%s, seed %d: %s\nreplay with: -args -seed=%d -trace", sys.name, seed, wrong, seed)
				if *printTrace {
					t.Log("\n" + strings.Join(s.trace, "\n"))
				}
			}
		}
	})
	return s
}

// verify fails the test if the history has a violation.
func (s *sim) verify(t *testing.T) {
	t.Helper()
	if report := s.violation(t.Name()); report != "" {
		t.Error(report)
	}
}

// violation is the shortest useful account of what no correct server could
// have done, or "" if there is nothing of the kind.
func (s *sim) violation(test string) string {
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
		fmt.Fprintf(&report, "replay with: go test ./lab -run %s -args -seed=%d -trace", test, s.seed)
		if *printTrace {
			report.WriteString("\n" + strings.Join(s.trace, "\n"))
		}
		return report.String()
	}
	return ""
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
