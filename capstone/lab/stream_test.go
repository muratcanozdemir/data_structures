package lab

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/broker"
	"github.com/muratcanozdemir/data_structures/capstone/objstore"
	"github.com/muratcanozdemir/data_structures/capstone/ring"
	"github.com/muratcanozdemir/data_structures/capstone/stream"
)

// Three brokers, three object store nodes, and two copies of one stream job
// running side by side. Whatever is broken, the output topic must end up with
// every result of the input, once each and in order.

const (
	streamParts    = 2
	streamSize     = 1000 // milliseconds
	streamSlide    = 500
	streamLateness = 200
)

type pipeline struct {
	// what the last reads found, by topic and partition
	logs     map[string][]broker.Message
	versions int // of objects
}

// unchecked is for requests whose replies the final check looks at itself.
var unchecked = Model{Step: func(state string, _ Op) (string, bool) { return state, true }}

func streamSystem() system {
	p := &pipeline{}
	return system{
		name:     "stream processor",
		nodes:    8,
		front:    3,
		timesOut: true,
		catchUp:  1500, // each result is a round trip, and there may be many
		calls: func(path string) bool {
			return strings.HasPrefix(path, "/topics/") || strings.HasPrefix(path, "/objects/")
		},
		start: p.start,
		next: func(s *sim, c int) request {
			// Out of order by up to 600 ms, so some events are too late.
			at := max(0, int64(s.now)*int64(tick/time.Millisecond)-s.rng.Int64N(600))
			value, _ := json.Marshal(stream.Event{Time: at, Value: s.rng.Int64N(100)})
			body, _ := json.Marshal(map[string]string{"key": fmt.Sprint("k", s.rng.IntN(8)), "value": string(value)})
			return request{key: "events/", model: unchecked, input: Append{string(value)}, method: http.MethodPost,
				path: "/topics/events/messages", body: string(body),
				answer: func(status int, _ string) (any, outcome) { return nil, judge(status, http.StatusOK) }}
		},
		final: func(*sim) []request {
			var reads []request
			for _, topic := range []string{"events", "windows"} {
				for part := range streamParts {
					name := fmt.Sprintf("%s/partitions/%d", topic, part)
					reads = append(reads, request{key: "read/" + name, model: unchecked, input: ReadLog{},
						method: http.MethodGet, path: "/topics/" + name + "?offset=0",
						answer: func(status int, body string) (any, outcome) {
							if status == http.StatusOK {
								var messages []broker.Message
								json.Unmarshal([]byte(body), &messages)
								p.logs[name] = messages
							}
							return nil, judge(status, http.StatusOK)
						}})
				}
			}
			return reads
		},
		check: p.check,
	}
}

func (p *pipeline) start(s *sim, id string) node {
	if id == s.ids[0] && s.lives[id] == 0 { // a new run
		p.logs, p.versions = map[string][]broker.Message{}, 0
	}
	brokers, stores := map[string]string{}, map[string]string{}
	for _, id := range s.ids[:3] {
		brokers[id] = s.address(id)
	}
	for _, id := range s.ids[3:6] {
		stores[id] = s.address(id)
	}
	path := filepath.Join(s.dir, id)
	switch {
	case brokers[id] != "":
		config := broker.Config{Nodes: brokers, Topics: map[string]int{"events": streamParts, "windows": streamParts}}
		server, err := broker.Open(id, path, config, broker.Options{Raft: raftOptions(s, id), Session: time.Hour})
		if err != nil {
			return s.cannotStart(id, err)
		}
		return node{server.Handler(), server.Close}
	case stores[id] != "":
		server, err := objstore.Open(id, path, objstore.Config{Nodes: stores, Data: 2, Parity: 1, Write: 2},
			objstore.Options{Options: raftOptions(s, id), CallTimeout: 15 * tick, ScrubEvery: -1,
				GossipEvery: 5*tick + 3*time.Millisecond, ReplaceAfter: -1,
				NewVersion: func() string {
					s.mu.Lock()
					defer s.mu.Unlock()
					p.versions++
					return fmt.Sprintf("%032x", p.versions)
				}})
		if err != nil {
			return s.cannotStart(id, err)
		}
		return node{server.Handler(), server.Close}
	}
	job, err := stream.New(streamConfig(s), stream.Options{Transport: s.transport(id),
		Every: 10, Timeout: 60 * tick, Poll: 5 * tick,
		Rand: rand.New(rand.NewPCG(s.seed, uint64(len(id))))})
	if err != nil {
		s.t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- job.Run(ctx) }()
	return node{http.NotFoundHandler(), func() error { cancel(); return <-done }}
}

func streamConfig(s *sim) stream.Config {
	config := stream.Config{Name: "lab", Input: "events", Partitions: streamParts, Output: "windows",
		Size: streamSize, Slide: streamSlide, Lateness: streamLateness,
		Idle: int64(20 * tick / time.Millisecond)}
	for _, id := range s.ids[:3] {
		config.Brokers = append(config.Brokers, s.address(id))
	}
	for _, id := range s.ids[3:6] {
		config.Stores = append(config.Stores, s.address(id))
	}
	return config
}

// check works out from the input, all at once and with none of the processor's
// code, what the output should be.
func (p *pipeline) check(s *sim) string {
	type window struct {
		end int64
		key string
	}
	results := map[window]*stream.Result{}
	mark, late := int64(1<<62), 0
	for part := range streamParts {
		latest := int64(-1)
		for _, m := range p.logs[fmt.Sprintf("events/partitions/%d", part)] {
			var e struct {
				stream.Event
				Idle string
			}
			if err := json.Unmarshal([]byte(m.Value), &e); err != nil {
				return err.Error()
			}
			if e.Idle != "" { // the job gave up waiting here
				latest = max(latest, e.Time)
				continue
			}
			if latest >= 0 && e.Time < latest-streamLateness {
				late++
				continue
			}
			latest = max(latest, e.Time)
			for start := int64(0); start <= e.Time; start += streamSlide {
				if e.Time >= start+streamSize {
					continue
				}
				id := window{start + streamSize, m.Key}
				r := results[id]
				if r == nil {
					r = &stream.Result{Start: start, End: id.end, Min: e.Value, Max: e.Value}
					results[id] = r
				}
				r.Count, r.Sum = r.Count+1, r.Sum+e.Value
				r.Min, r.Max = min(r.Min, e.Value), max(r.Max, e.Value)
			}
		}
		mark = min(mark, latest-streamLateness)
	}
	var due []window
	for id := range results {
		if id.end <= mark {
			due = append(due, id)
		}
	}
	slices.SortFunc(due, func(a, b window) int { return cmp.Or(cmp.Compare(a.end, b.end), cmp.Compare(a.key, b.key)) })

	outputs := ring.New([]string{"0", "1"}, 100) // as the broker places keys
	want := make([][]string, streamParts)
	for _, id := range due {
		value, _ := json.Marshal(results[id])
		part := 0
		if outputs.Shard(id.key) == "1" {
			part = 1
		}
		want[part] = append(want[part], id.key+" "+string(value))
	}
	for part := range streamParts {
		var got []string
		for _, m := range p.logs[fmt.Sprintf("windows/partitions/%d", part)] {
			got = append(got, m.Key+" "+m.Value)
		}
		if !slices.Equal(got, want[part]) {
			at := 0
			for at < len(got) && at < len(want[part]) && got[at] == want[part][at] {
				at++
			}
			return fmt.Sprintf("output partition %d has %d results, not %d; they differ first at %d: %q, not %q",
				part, len(got), len(want[part]), at, got[at:min(at+1, len(got))], want[part][at:min(at+1, len(want[part]))])
		}
	}
	s.note("%d results, %d events late", len(due), late)
	if len(due) < 20 || late == 0 {
		return fmt.Sprintf("only %d results and %d late events: too few to mean much", len(due), late)
	}
	return ""
}

func TestStreamProcessor(t *testing.T) {
	t.Parallel()
	run(t, streamSystem())
}
