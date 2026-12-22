package stream

import (
	"context"
	"encoding/gob"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/broker"
)

// fake is a one-node stand-in for the broker and the object store: just enough
// of their HTTP interfaces for a job, with the broker's rule that a producer
// number must rise.
type fake struct {
	mu         sync.Mutex
	topics     map[string][][]broker.Message // by topic, then partition
	last       map[string]uint64             // by producer
	objects    map[string][]byte
	failObject bool
}

func newFake() (*fake, string) {
	f := &fake{topics: map[string][][]broker.Message{}, last: map[string]uint64{}, objects: map[string][]byte{}}
	server := httptest.NewServer(f)
	return f, strings.TrimPrefix(server.URL, "http://")
}

func (f *fake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	switch {
	case parts[0] == "objects":
		if f.failObject {
			http.Error(w, "down", http.StatusInternalServerError)
			return
		}
		name := strings.Join(parts[1:], "/")
		if r.Method == http.MethodPut {
			f.objects[name], _ = io.ReadAll(r.Body)
			return
		}
		data, ok := f.objects[name]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Write(data)
	case parts[0] == "forward":
		var in broker.Forwarded
		if err := gob.NewDecoder(r.Body).Decode(&in); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if in.Seq <= f.last[in.Producer] {
			http.Error(w, "old", http.StatusConflict)
			return
		}
		f.last[in.Producer] = in.Seq
		f.add(parts[1], 0, in.Key, in.Value)
		log := f.topics[parts[1]][0]
		log[len(log)-1].Headers = in.Headers
	case r.Method == http.MethodPost:
		var in struct {
			Partition int
			Producer  string
			Seq       uint64
			Key       string
			Value     string
		}
		json.NewDecoder(r.Body).Decode(&in)
		if in.Producer != "" {
			if in.Seq <= f.last[in.Producer] {
				http.Error(w, "old", http.StatusConflict)
				return
			}
			f.last[in.Producer] = in.Seq
		}
		f.add(parts[1], in.Partition, in.Key, in.Value)
		json.NewEncoder(w).Encode(broker.Receipt{})
	default:
		var partition int
		fmt.Sscan(parts[3], &partition)
		var offset, max int
		fmt.Sscanf(r.URL.RawQuery, "offset=%d&max=%d", &offset, &max)
		log := f.topics[parts[1]]
		var out []broker.Message
		if partition < len(log) {
			for _, m := range log[partition] {
				if int(m.Offset) >= offset && len(out) < max {
					out = append(out, m)
				}
			}
		}
		json.NewEncoder(w).Encode(out)
	}
}

func (f *fake) add(topic string, partition int, key, value string) {
	for len(f.topics[topic]) <= partition {
		f.topics[topic] = append(f.topics[topic], nil)
	}
	log := &f.topics[topic][partition]
	*log = append(*log, broker.Message{Offset: uint64(len(*log)), Key: key, Value: value})
}

func (f *fake) event(partition int, key string, time, value int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.add("in", partition, key, fmt.Sprintf(`{"time":%d,"value":%d}`, time, value))
}

func (f *fake) results() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	if len(f.topics["out"]) == 0 {
		return nil
	}
	for _, m := range f.topics["out"][0] {
		out = append(out, m.Key+" "+m.Value)
	}
	return out
}

func job(t *testing.T, addr string, idle int64) *Job {
	t.Helper()
	j, err := New(Config{Name: "j", Brokers: []string{addr}, Stores: []string{addr}, Input: "in", Partitions: 2,
		Output: "out", Size: 10, Lateness: 0, Idle: idle}, Options{Batch: 2, Every: 1})
	if err != nil {
		t.Fatal(err)
	}
	return j
}

func drain(t *testing.T, j *Job) {
	t.Helper()
	for range 20 {
		if n, err := j.Step(t.Context()); err != nil {
			t.Fatal(err)
		} else if n == 0 {
			return
		}
	}
	t.Fatal("job never caught up")
}

func TestNewRejects(t *testing.T) {
	good := Config{Name: "j", Brokers: []string{"b"}, Stores: []string{"s"}, Input: "in", Partitions: 1, Output: "out", Size: 10}
	if _, err := New(good, Options{}); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*Config){
		"no name":        func(c *Config) { c.Name = "" },
		"same topic":     func(c *Config) { c.Output = "in" },
		"no brokers":     func(c *Config) { c.Brokers = nil },
		"no partitions":  func(c *Config) { c.Partitions = 0 },
		"slide too big":  func(c *Config) { c.Slide = 11 },
		"too many slide": func(c *Config) { c.Slide = 0; c.Size = 1001; c.Slide = 1; c.Size = 5000 },
		"lateness":       func(c *Config) { c.Lateness = -1 },
		"idle":           func(c *Config) { c.Idle = -1 },
	} {
		c := good
		change(&c)
		if _, err := New(c, Options{}); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestJobResultsAndRestart(t *testing.T) {
	f, addr := newFake()
	for p := range 2 {
		f.event(p, "a", 1, 1)
		f.event(p, "a", 5, 2)
		f.event(p, "a", 25, 3) // moves the watermark past [0,10)
	}
	j := drain2(t, job(t, addr, 0))
	want := f.results()
	if len(want) != 1 || !strings.Contains(want[0], `"count":4`) || !strings.Contains(want[0], `"sum":6`) {
		t.Fatalf("results: %v", want)
	}
	// A fresh job restores the checkpoint and writes nothing twice.
	again := drain2(t, job(t, addr, 0))
	if again.windows.Emitted != j.windows.Emitted || len(f.results()) != len(want) {
		t.Fatalf("restart changed the results: %v", f.results())
	}
	// A copy that lost its checkpoint recomputes the same results, which the
	// broker refuses as old: still no duplicates.
	f.mu.Lock()
	clear(f.objects)
	f.mu.Unlock()
	drain2(t, job(t, addr, 0))
	if got := f.results(); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("a replay duplicated or changed results: %v", got)
	}
}

func drain2(t *testing.T, j *Job) *Job { drain(t, j); return j }

func TestJobIdlePartition(t *testing.T) {
	f, addr := newFake()
	f.event(0, "a", 1, 1)
	f.event(0, "a", 40, 1) // partition 1 never speaks
	drain(t, job(t, addr, 0))
	if len(f.results()) != 0 {
		t.Fatal("a silent partition did not hold results back")
	}
	// With an idle limit, the job writes a marker into the silent partition.
	j := job(t, addr, 1)
	for range 3 {
		time.Sleep(3 * time.Millisecond)
		drain(t, j)
	}
	f.mu.Lock()
	markers := len(f.topics["in"][1])
	f.mu.Unlock()
	if markers == 0 {
		t.Fatal("no marker written")
	}
	drain(t, j)
	if len(f.results()) == 0 {
		t.Fatal("the marker did not release the results")
	}
}

func TestJobLost(t *testing.T) {
	f, addr := newFake()
	f.event(0, "a", 1, 1)
	f.event(1, "a", 1, 1)
	j := job(t, addr, 0)
	drain(t, j)
	f.mu.Lock()
	f.topics["in"][0] = f.topics["in"][0][1:] // the broker trimmed what was not read
	f.topics["in"][0] = append(f.topics["in"][0], broker.Message{Offset: 5, Value: `{"time":2,"value":1}`})
	f.mu.Unlock()
	j.windows.Offsets[0] = 1
	if _, err := j.Step(t.Context()); !strings.Contains(fmt.Sprint(err), "trimmed") {
		t.Fatalf("got %v", err)
	}
}

func TestCheckpointFailures(t *testing.T) {
	f, addr := newFake()
	f.failObject = true
	j := job(t, addr, 0)
	if _, err := j.Step(t.Context()); err == nil {
		t.Fatal("a store failure was ignored")
	}
	f.failObject = false
	f.objects["checkpoints/j"] = []byte("not json")
	if _, err := job(t, addr, 0).Step(t.Context()); err == nil || !strings.Contains(err.Error(), "unreadable") {
		t.Fatalf("got %v", err)
	}
	f.objects["checkpoints/j"] = []byte(`{"spec":"other"}`)
	if _, err := job(t, addr, 0).Step(t.Context()); err == nil || !strings.Contains(err.Error(), "other settings") {
		t.Fatalf("got %v", err)
	}
	spec := job(t, addr, 0).spec
	f.objects["checkpoints/j"] = []byte(`{"spec":"` + spec + `","state":{"offsets":[0],"latest":[-1]}}`)
	if _, err := job(t, addr, 0).Step(t.Context()); err == nil || !strings.Contains(err.Error(), "partitions") {
		t.Fatalf("got %v", err)
	}
}

type unreachable struct{ calls atomic.Int32 }

func (u *unreachable) RoundTrip(*http.Request) (*http.Response, error) {
	u.calls.Add(1)
	return nil, errors.New("unreachable")
}

// Rounds that keep failing come further apart.
func TestRunBacksOff(t *testing.T) {
	transport := &unreachable{}
	job, err := New(Config{Name: "j", Input: "in", Output: "out", Partitions: 1, Size: 1000,
		Brokers: []string{"broker"}, Stores: []string{"store"}},
		Options{Poll: time.Millisecond, Transport: transport})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	if err := job.Run(ctx); err != nil {
		t.Fatal(err)
	}
	// Every millisecond would be hundreds of calls. Doubling from two, at
	// half the wait each time, makes at most ten.
	if n := transport.calls.Load(); n < 2 || n > 12 {
		t.Fatalf("%d calls", n)
	}
}

// What is not an event goes to the topic for invalid messages, once however
// often the input is read.
func TestInvalidMessagesAreSentOnOnce(t *testing.T) {
	f, addr := newFake()
	f.mu.Lock()
	f.add("in", 0, "a", "nonsense")
	f.mu.Unlock()
	f.event(0, "a", 1, 1)
	f.event(1, "a", 1, 1)
	invalid := func() *Job {
		j, err := New(Config{Name: "j", Brokers: []string{addr}, Stores: []string{addr}, Input: "in", Partitions: 2,
			Output: "out", Invalid: "bad", Size: 10}, Options{Every: 1})
		if err != nil {
			t.Fatal(err)
		}
		return j
	}
	drain(t, invalid())
	clear(f.objects) // a job that lost its checkpoint reads it all again
	drain(t, invalid())
	got := f.topics["bad"][0]
	if len(got) != 1 || got[0].Value != "nonsense" || got[0].Headers[broker.ReasonHeader] != "not an event" ||
		got[0].Headers[broker.OriginHeader] != "in/0/0" {
		t.Fatal(got)
	}
	if _, err := New(Config{Name: "j", Brokers: []string{"b"}, Stores: []string{"s"}, Input: "in", Partitions: 1,
		Output: "out", Invalid: "in", Size: 10}, Options{}); err == nil {
		t.Fatal("the input as its own channel for invalid messages")
	}
}
