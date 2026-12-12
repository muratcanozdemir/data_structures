package lab

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/objstore"
)

// The object store: six nodes, each object cut into four shards and two of
// parity. On top of crashes, partitions and lost messages, disks are emptied
// and files damaged.

// Besides the keys that clients keep changing there are objects written once,
// which only repair can keep alive.
const keptObjects = 4

type objects struct {
	s       *sim
	servers map[string]*objstore.Server
	version int

	// One disk at a time is damaged. The next waits until that node has been
	// scrubbed clean, which is as much as the store promises to survive.
	damaged   string
	damagedAt int
	scrubs    []scrub

	damages, repaired int
}

type scrub struct {
	node    string
	started int
	done    chan scrubbed
}

type scrubbed struct {
	got objstore.Scrubbed
	err error
}

func (o *objects) start(s *sim, id string) node {
	if o.s != s { // a new run
		*o = objects{s: s, servers: map[string]*objstore.Server{}}
	}
	options := objstore.Options{Options: raftOptions(s, id), CallTimeout: 15 * tick, ScrubEvery: -1,
		NewVersion: func() string {
			s.mu.Lock()
			defer s.mu.Unlock()
			o.version++
			return fmt.Sprintf("%032x", o.version)
		}}
	config := objstore.Config{Nodes: s.addresses(), Data: 4, Parity: 2, Write: 5}
	server, err := objstore.Open(id, filepath.Join(s.dir, id), config, options)
	if err != nil {
		s.t.Fatal(err)
	}
	o.servers[id] = server
	return node{server.Handler(), server.Close}
}

func (o *objects) scrub(s *sim, id string) scrub {
	server, done := o.servers[id], make(chan scrubbed, 1)
	go func() {
		got, err := server.Scrub(context.Background())
		done <- scrubbed{got, err}
	}()
	s.nudge()
	return scrub{id, s.now, done}
}

// collect takes in the scrubs that have finished.
func (o *objects) collect(s *sim) {
	var running []scrub
	for _, c := range o.scrubs {
		select {
		case r := <-c.done:
			o.repaired += r.got.Repaired
			s.note("scrub of %s: %+v %v", c.node, r.got, r.err)
			// It must have begun after anything under way at the time of the
			// damage was over: no request lasts 300 ticks.
			if c.node == o.damaged && r.err == nil && c.started > o.damagedAt+300 {
				o.damaged = ""
			}
		default:
			running = append(running, c)
		}
	}
	o.scrubs = running
}

// damage empties a disk, or spoils one file on it.
func (o *objects) damage(s *sim) {
	id := s.ids[s.rng.IntN(len(s.ids))]
	dir := filepath.Join(s.dir, id, "shards")
	files, err := filepath.Glob(filepath.Join(dir, "*"))
	if err != nil || len(files) == 0 {
		return
	}
	if s.rng.IntN(2) == 0 {
		s.note("empty the disk of %s", id)
		err = os.RemoveAll(dir)
	} else {
		file := files[s.rng.IntN(len(files))]
		s.note("damage %s on %s", filepath.Base(file), id)
		var data []byte
		if data, err = os.ReadFile(file); err == nil && len(data) > 0 {
			data[s.rng.IntN(len(data))] ^= 1 // the same length, one bit out
			err = os.WriteFile(file, data, 0o600)
		}
	}
	if err != nil {
		s.t.Fatal(err)
	}
	o.damaged, o.damagedAt = id, s.now
	o.damages++
}

func (o *objects) fault(s *sim) {
	o.collect(s)
	// Repair the damaged node as soon as a scrub of it can count.
	if o.damaged != "" && s.now > o.damagedAt+300 && s.nodes[o.damaged] != nil {
		o.scrubs = append(o.scrubs, o.scrub(s, o.damaged))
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
			if s.nodes[id] != nil {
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
	clean := false
	for round := 0; round < 5 && !clean; round++ {
		clean = true
		for _, id := range s.ids {
			c := o.scrub(s, id)
			for waiting := true; waiting; {
				select {
				case r := <-c.done:
					waiting = false
					o.repaired += r.got.Repaired
					s.note("round %d, scrub of %s: %+v %v", round, id, r.got, r.err)
					clean = clean && r.err == nil && r.got.Repaired == 0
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
	first := s.rng.IntN(len(s.ids))
	for _, i := range []int{first, (first + 1 + s.rng.IntN(len(s.ids)-1)) % len(s.ids)} {
		s.note("empty the disk of %s", s.ids[i])
		if err := os.RemoveAll(filepath.Join(s.dir, s.ids[i], "shards")); err != nil {
			s.t.Fatal(err)
		}
	}
	s.t.Logf("seed %d: %d disks damaged, %d shards rebuilt", s.seed, o.damages, o.repaired)
	if o.damages < 2 || o.repaired == 0 {
		s.t.Errorf("seed %d damaged %d disks and rebuilt %d shards: too few to mean much",
			s.seed, o.damages, o.repaired)
	}
	reads := []request{objectRead("k0"), objectRead("k1"), objectRead("k2")}
	for i := range keptObjects {
		reads = append(reads, objectRead(fmt.Sprint("kept", i)))
	}
	return reads
}

func objectSystem() system {
	o := &objects{}
	return system{
		name: "object store", nodes: 6, ticks: 2400,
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
	run(t, objectSystem())
	t.Log(time.Since(start))
}
