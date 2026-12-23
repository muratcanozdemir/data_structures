package lab

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/objstore"
)

// The object store: eight nodes, five of which keep the metadata at first, each
// object cut into four shards and two of parity. On top of crashes, partitions
// and lost messages, disks are emptied, files damaged, nodes die for good, and
// those that keep the metadata are replaced.

const (
	metadataNodes = 5
	suspectAfter  = 50  // ticks of silence before new shards go elsewhere
	deadAfter     = 200 // and before a node's shards are moved
	replaceAfter  = 300 // and before the leader replaces it, if it votes
)

// Besides the keys that clients keep changing there are objects written once,
// which only repair can keep alive.
const keptObjects = 4

type objects struct {
	s       *sim
	servers map[string]*objstore.Server
	version int

	// One disk at a time is damaged. The next waits until a round of scrubs of
	// every node finds nothing to do, which is as much as the store promises to
	// survive. A clean scrub of that node alone would not say enough: its shards
	// may have been given to others that have yet to rebuild them.
	damaged   string
	damagedAt int
	scrubs    []scrub

	// A node that dies never returns. That too is a lost disk, and is waited
	// for in the same way.
	dead map[string]bool
	// Who keeps the metadata, as a leader last said.
	voters []string
	round  []scrub // the one being watched, after damage or a death
	clean  bool

	damages, repaired, moved, deaths int
	spoiled                          map[string]string // files damaged, and with what

	replaced int // dead nodes removed from those that vote, over all runs
}

type scrub struct {
	node    string
	started int
	done    chan scrubbed
	// What collect took from done, for the round that is waiting on it too.
	got *scrubbed
}

type scrubbed struct {
	got  objstore.Scrubbed
	err  error
	over bool
}

func (o *objects) start(s *sim, id string) node {
	if o.s != s { // a new run
		*o = objects{s: s, servers: map[string]*objstore.Server{}, dead: map[string]bool{},
			spoiled: map[string]string{}, voters: slices.Clone(s.ids[:metadataNodes]), replaced: o.replaced}
	}
	if o.dead[id] { // the simulator may try to restart it
		return node{http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "gone", http.StatusServiceUnavailable)
		}), func() error { return nil }}
	}
	options := objstore.Options{Options: raftOptions(s, id), CallTimeout: 15 * tick, ScrubEvery: -1,
		Address: s.address(id), SuspectAfter: suspectAfter * tick, DeadAfter: deadAfter * tick,
		ReplaceAfter: replaceAfter * tick,
		// Off the beat of the other timers, so that they do not race.
		GossipEvery: 5*tick + 3*time.Millisecond,
		NewVersion: func() string {
			s.mu.Lock()
			defer s.mu.Unlock()
			o.version++
			return fmt.Sprintf("%032x", o.version)
		}}
	config := objstore.Config{Nodes: map[string]string{}, Data: 4, Parity: 2, Write: 5}
	for _, id := range s.ids[:metadataNodes] {
		config.Nodes[id] = s.address(id)
	}
	server, err := objstore.Open(id, filepath.Join(s.dir, id), config, options)
	if err != nil {
		return s.cannotStart(id, err)
	}
	o.servers[id] = server
	return node{server.Handler(), server.Close}
}

func (o *objects) scrub(s *sim, id string) scrub {
	server, done := o.servers[id], make(chan scrubbed, 1)
	go func() {
		got, err := server.Scrub(context.Background())
		done <- scrubbed{got: got, err: err}
	}()
	s.nudge()
	return scrub{id, s.now, done, new(scrubbed)}
}

// collect takes in the scrubs that have finished.
func (o *objects) collect(s *sim) {
	var running []scrub
	for _, c := range o.scrubs {
		select {
		case r := <-c.done:
			r.over = true
			*c.got = r
			o.repaired += r.got.Repaired
			o.moved += r.got.Moved
			s.note("scrub of %s: %+v %v", c.node, r.got, r.err)
		default:
			running = append(running, c)
		}
	}
	o.scrubs = running
}

// damage empties a disk, or spoils one file on it.
func (o *objects) damage(s *sim) {
	// Now and then the node itself goes: at most two, and only one that votes
	// on the metadata until it has been replaced, so that it can still be
	// written. In every other run the first fault is such a death, since a
	// repair takes long enough to leave few runs to chance.
	early := o.deaths == 0 && s.seed%2 == 0
	if (early || s.rng.IntN(3) == 0) && o.kill(s) {
		return
	}
	id := s.ids[s.rng.IntN(len(s.ids))]
	if o.dead[id] {
		return
	}
	d, dir := s.disks[id], filepath.Join(s.dir, id, "shards")
	names, err := d.ReadDir(dir)
	if err != nil || len(names) == 0 {
		return
	}
	var files []string
	for _, name := range names {
		files = append(files, filepath.Join(dir, name))
	}
	if s.rng.IntN(2) == 0 {
		s.note("empty the disk of %s", id)
		d.Lose(dir)
	} else {
		// Rather an object that is written once, where damage stays until
		// something repairs it. Those were the first versions.
		var lasting []string
		for _, file := range files {
			version, _, _ := strings.Cut(filepath.Base(file), ".")
			if n, err := strconv.ParseUint(version, 16, 64); err == nil && n <= keptObjects {
				lasting = append(lasting, file)
			}
		}
		if len(lasting) > 0 {
			files = lasting
		}
		file := files[s.rng.IntN(len(files))]
		s.note("damage %s on %s", filepath.Base(file), id)
		var data []byte
		if data, err = d.ReadFile(file); err == nil && len(data) > 0 {
			bit := 8 * s.rng.IntN(len(data))
			data[bit/8] ^= 1 // the same length, one bit out
			err = d.Flip(file, bit)
			o.spoiled[file] = string(data)
		}
	}
	if err != nil {
		s.t.Fatal(err)
	}
	o.damaged, o.damagedAt, o.round = id, s.now, nil
	o.damages++
}

func (o *objects) kill(s *sim) bool {
	// The first to die votes on the metadata, so that there is one to replace.
	among := s.ids
	if o.deaths == 0 {
		among = o.voters
	}
	id := among[s.rng.IntN(len(among))]
	if o.deaths == 2 || o.dead[id] || s.nodes[id] == nil {
		return false
	}
	for other := range o.dead {
		if slices.Contains(o.voters, id) && slices.Contains(o.voters, other) {
			return false
		}
	}
	s.note("%s dies", id)
	o.dead[id] = true
	s.stop(id)
	o.damaged, o.damagedAt, o.round = id, s.now, nil
	o.damages++
	o.deaths++
	return true
}

// members is who keeps the metadata, according to a node that believes it leads.
func (o *objects) members(s *sim) (objstore.Members, bool) {
	for _, id := range s.ids {
		if s.nodes[id] == nil || o.dead[id] {
			continue
		}
		w := httptest.NewRecorder()
		s.nodes[id].handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://"+s.address(id)+"/metadata", nil))
		var m objstore.Members
		if w.Code != http.StatusOK {
			continue
		}
		if err := json.Unmarshal(w.Body.Bytes(), &m); err != nil {
			s.t.Fatal(err)
		}
		if m.Leader == id {
			return m, true
		}
	}
	return objstore.Members{}, false
}

// operate asks, now and then, for the next step of swapping one of those that
// keep the metadata for another, to move the work about. The dead are left to
// the leader to replace.
func (o *objects) operate(s *sim) {
	m, ok := o.members(s)
	if !ok {
		return
	}
	if !slices.Equal(m.Voters, o.voters) {
		for _, id := range o.voters {
			if o.dead[id] && !slices.Contains(m.Voters, id) {
				o.replaced++
			}
		}
		o.voters = m.Voters
		s.note("voters %v", m.Voters)
	}
	var spares []string
	for _, id := range s.ids {
		in := slices.Contains(m.Voters, id) || slices.Contains(m.Learners, id)
		if in && o.dead[id] {
			return
		}
		if !in && !o.dead[id] {
			spares = append(spares, id)
		}
	}
	pick := func(from []string) string { return from[s.rng.IntN(len(from))] }
	var path string
	switch {
	case len(m.Learners) > 0:
		path = "promote/" + m.Learners[0]
	case len(m.Voters) > metadataNodes:
		path = "remove/" + pick(m.Voters)
	case s.rng.IntN(3) == 0 && len(spares) > 0:
		path = "add/" + pick(spares)
	default:
		return
	}
	s.note("ask to %s", path)
	// Every node is asked. Only a leader will act, and there may be two.
	for _, id := range s.ids {
		if s.nodes[id] == nil || o.dead[id] {
			continue
		}
		handler := s.nodes[id].handler
		r := httptest.NewRequest(http.MethodPost, "http://"+s.address(id)+"/metadata/"+path, nil)
		go handler.ServeHTTP(httptest.NewRecorder(), r)
		s.nudge()
	}
}

// watch looks for a round of scrubs, of every node that is left, begun long
// enough after a death, in which nothing fails and nothing needs doing.
func (o *objects) watch(s *sim) {
	if o.damaged == "" {
		return
	}
	if o.round != nil {
		for _, c := range o.round {
			if !c.got.over {
				return // still running
			}
		}
		for _, c := range o.round {
			r := *c.got
			o.clean = o.clean && r.err == nil && r.got.Repaired == 0 && r.got.Moved == 0
		}
		if o.round = nil; o.clean {
			o.damaged = ""
			return
		}
		// Go straight on to the next round, so that the next damage is not
		// kept waiting.
	}
	// The round must begin after anything under way at the time of the damage
	// is over: no request lasts 300 ticks. A death is noticed only later.
	wait := 300
	if o.dead[o.damaged] {
		wait += deadAfter
	}
	if s.now <= o.damagedAt+wait {
		return
	}
	for _, id := range s.ids {
		if !o.dead[id] && s.nodes[id] == nil {
			return
		}
	}
	o.clean = true
	for _, id := range s.ids {
		if !o.dead[id] {
			c := o.scrub(s, id)
			o.round = append(o.round, c)
			o.scrubs = append(o.scrubs, c)
		}
	}
}

func (o *objects) fault(s *sim) {
	o.watch(s)
	o.collect(s)
	// Repair the damaged node as soon as a scrub of it can count.
	if o.damaged != "" && !o.dead[o.damaged] && s.now > o.damagedAt+300 && s.nodes[o.damaged] != nil {
		o.scrubs = append(o.scrubs, o.scrub(s, o.damaged))
	}
	// Apart from the other faults, so that there are no fewer of them.
	if s.rng.IntN(3) == 0 {
		o.operate(s)
	}
	switch s.rng.IntN(5) {
	case 0, 1:
		s.fault()
	case 2:
		if o.damaged == "" {
			o.damage(s)
		}
	default:
		for _, id := range s.ids {
			if s.nodes[id] != nil && !o.dead[id] {
				o.scrubs = append(o.scrubs, o.scrub(s, id))
			}
		}
	}
}

// final repairs everything, with the network mended, before the last reads.
// Within a few rounds every node's scrub must come to find nothing wrong:
// nothing may be beyond repair. A message can still straggle, so one round that
// fails proves nothing.
func (o *objects) final(s *sim) []request {
	// damaged lists the spoiled files that are still as they were spoiled.
	damaged := func() (out []string) {
		for _, file := range slices.Sorted(maps.Keys(o.spoiled)) {
			id := filepath.Base(filepath.Dir(filepath.Dir(file)))
			if data, err := s.disks[id].ReadFile(file); err == nil && !o.dead[id] && string(data) == o.spoiled[file] {
				out = append(out, file)
			}
		}
		return out
	}
	// A node keeps a bad copy of a shard it has given away until it hears that
	// the new holder has a good one, which a slow reply can delay.
	clean := false
	for round := 0; round < 8 && !(clean && len(damaged()) == 0); round++ {
		clean = true
		for _, id := range s.ids {
			if o.dead[id] {
				continue
			}
			c := o.scrub(s, id)
			for waiting := true; waiting; {
				select {
				case r := <-c.done:
					waiting = false
					o.repaired += r.got.Repaired
					o.moved += r.got.Moved
					s.note("round %d, scrub of %s: %+v %v", round, id, r.got, r.err)
					clean = clean && r.err == nil && r.got.Repaired == 0 && r.got.Moved == 0
				default:
					s.deliver()
					s.collect()
					s.pass()
				}
			}
		}
	}
	if !clean {
		s.t.Errorf("seed %d: repair never finished\n%s", s.seed, strings.Join(s.trace[max(0, len(s.trace)-40):], "\n"))
	}
	// Repair must have restored all six shards of everything, so that any two
	// disks can go again, and the last reads still find it all.
	// No damaged file may have passed for a good one.
	for _, file := range damaged() {
		id := filepath.Base(filepath.Dir(filepath.Dir(file)))
		s.t.Errorf("seed %d: %s on %s is still damaged", s.seed, filepath.Base(file), id)
	}
	var left []string
	for _, id := range s.ids {
		if !o.dead[id] {
			left = append(left, id)
		}
	}
	first := s.rng.IntN(len(left))
	for _, i := range []int{first, (first + 1 + s.rng.IntN(len(left)-1)) % len(left)} {
		s.note("empty the disk of %s", left[i])
		s.disks[left[i]].Lose(filepath.Join(s.dir, left[i], "shards"))
	}
	s.t.Logf("seed %d: %d disks damaged, %d nodes dead, %d shards rebuilt, %d moved",
		s.seed, o.damages, o.deaths, o.repaired, o.moved)
	if o.damages < 2 && o.moved == 0 || o.repaired == 0 {
		s.t.Errorf("seed %d damaged %d disks and rebuilt %d shards: too few to mean much",
			s.seed, o.damages, o.repaired)
	}
	reads := []request{objectRead("k0"), objectRead("k1"), objectRead("k2")}
	for i := range keptObjects {
		reads = append(reads, objectRead(fmt.Sprint("kept", i)))
	}
	return reads
}

func objectSystem() system { return (&objects{}).system() }

func (o *objects) system() system {
	return system{
		name: "object store", nodes: 8, ticks: 2400,
		start: o.start,
		setup: func(s *sim) (writes []request) {
			for i := range keptObjects {
				writes = append(writes, objectWrite(fmt.Sprint("kept", i), http.MethodPut, s.value()))
			}
			return writes
		},
		fault: o.fault,
		final: o.final,
		next: func(s *sim, c int) request {
			key := fmt.Sprint("k", s.rng.IntN(3))
			switch s.rng.IntN(5) {
			case 0, 1:
				return objectWrite(key, http.MethodPut, s.value())
			case 2:
				return objectWrite(key, http.MethodDelete, "")
			}
			return objectRead(key)
		},
	}
}

func objectWrite(key, method, value string) request {
	return request{key: "objects/" + key, model: Register, input: Write{value}, method: method,
		path: "/objects/" + key, body: value, answer: func(status int, _ string) (any, outcome) {
			return nil, judge(status, http.StatusCreated, http.StatusNoContent)
		}}
}

func objectRead(key string) request {
	return request{key: "objects/" + key, model: Register, input: Read{}, method: http.MethodGet,
		path: "/objects/" + key, answer: func(status int, body string) (any, outcome) {
			if status == http.StatusNotFound {
				return "", happened
			}
			return body, judge(status, http.StatusOK)
		}}
}

func TestObjectStore(t *testing.T) {
	t.Parallel()
	start := time.Now()
	o := &objects{}
	run(t, o.system())
	// The faults must not have stopped the replacements from happening.
	if t.Log(o.replaced, "dead metadata nodes replaced"); o.replaced == 0 && *onlySeed == 0 {
		t.Error("no dead metadata node was replaced")
	}
	t.Log(time.Since(start))
}
