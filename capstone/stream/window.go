package stream

import (
	"cmp"
	"encoding/json"
	"maps"
	"slices"

	"github.com/muratcanozdemir/data_structures/capstone/broker"
	"github.com/muratcanozdemir/data_structures/capstone/heap"
)

// maxTime keeps every window's end far from overflowing.
const maxTime = 1 << 53

// Event is what a message on the input topic holds. The message's key says
// what it is about.
type Event struct {
	Time  int64 `json:"time"` // when it happened, in milliseconds
	Value int64 `json:"value"`
}

// marker is what a job writes into a partition of its input that has gone
// quiet: it is taken to have reached Time. Idle names the job.
type marker struct {
	Idle string `json:"idle"`
	Time int64  `json:"time"`
}

// Result is what a message on the output topic holds: the events of one key in
// one window, from Start up to but not including End.
type Result struct {
	Start int64 `json:"start"`
	End   int64 `json:"end"`
	Count int64 `json:"count"`
	Sum   int64 `json:"sum"`
	Min   int64 `json:"min"`
	Max   int64 `json:"max"`
}

// output is a result and its place in the sequence of all results.
type output struct {
	Key    string
	Result Result
	Number uint64 // from 1
}

type windowID struct {
	End int64
	Key string
}

func (a windowID) less(b windowID) bool {
	return cmp.Or(cmp.Compare(a.End, b.End), cmp.Compare(a.Key, b.Key)) < 0
}

// state is everything a job knows, and all that a checkpoint holds.
type state struct {
	Offsets []uint64 `json:"offsets"` // by partition: the next to read
	Latest  []int64  `json:"latest"`  // by partition: the latest event time, or -1
	Emitted uint64   `json:"emitted"` // results numbered so far
	Late    uint64   `json:"late"`    // events dropped for being late
	Bad     uint64   `json:"bad"`     // messages that were not events
	Open    []open   `json:"open"`    // filled in only for a checkpoint
}

type open struct {
	Key    string `json:"key"`
	Result Result `json:"result"`
}

// windows turns events into results. What it emits depends only on what is in
// each partition, never on the order the partitions are read in.
type windows struct {
	size, slide, lateness int64
	state
	results map[windowID]*Result
	due     *heap.Heap[windowID] // the open windows, earliest end first
}

func newWindows(size, slide, lateness int64, from state) *windows {
	w := &windows{size: size, slide: slide, lateness: lateness, state: from,
		results: map[windowID]*Result{}, due: heap.New(windowID.less)}
	for _, o := range from.Open {
		id := windowID{o.Result.End, o.Key}
		w.results[id] = &o.Result
		w.due.Push(id)
	}
	w.Open = nil
	return w
}

// checkpoint is the state with the open windows written out.
func (w *windows) checkpoint() state {
	s := w.state
	for _, id := range slices.SortedFunc(maps.Keys(w.results), func(a, b windowID) int {
		return cmp.Or(cmp.Compare(a.End, b.End), cmp.Compare(a.Key, b.Key))
	}) {
		s.Open = append(s.Open, open{id.Key, *w.results[id]})
	}
	return s
}

// The formats of what a job reads and writes. An event may leave its format
// unsaid.
const (
	eventFormat  = "event/1"
	resultFormat = "window/1"
)

// ANCHOR: add

// add takes the next message of a partition, for the job of the given name. A
// message that is not an event it counts, and says what is wrong with it.
func (w *windows) add(partition int, m broker.Message, job string) (invalid string) {
	w.Offsets[partition] = m.Offset + 1
	var e struct {
		Time, Value *int64
		Idle        *string
	}
	// Another format, or a later version, may give these names other meanings.
	if f := m.Headers[broker.FormatHeader]; f != "" && f != eventFormat {
		w.Bad++
		return "unknown format"
	}
	err := json.Unmarshal([]byte(m.Value), &e)
	if err == nil && e.Idle != nil && e.Time != nil && *e.Time >= 0 && *e.Time < maxTime {
		// Another job's markers are its own business.
		if *e.Idle == job {
			w.Latest[partition] = max(w.Latest[partition], *e.Time)
		}
		return ""
	}
	if err != nil || e.Time == nil || e.Value == nil || *e.Time < 0 || *e.Time >= maxTime {
		w.Bad++
		return "not an event"
	}
	// Late is judged by this partition alone. Judging by the others too would
	// make it depend on which of them happened to be read first.
	latest := w.Latest[partition]
	if latest >= 0 && *e.Time < latest-w.lateness {
		w.Late++
		return ""
	}
	w.Latest[partition] = max(latest, *e.Time)
	// Every window that covers the time: those starting in (time-size, time].
	for start := *e.Time - *e.Time%w.slide; start > *e.Time-w.size && start >= 0; start -= w.slide {
		id := windowID{start + w.size, m.Key}
		r := w.results[id]
		if r == nil {
			r = &Result{Start: start, End: id.End, Min: *e.Value, Max: *e.Value}
			w.results[id] = r
			w.due.Push(id)
		}
		r.Count++
		r.Sum += *e.Value // wraps around if the values are huge
		r.Min, r.Max = min(r.Min, *e.Value), max(r.Max, *e.Value)
	}
	return ""
}

// watermark is the time before which no more events will be counted: every
// partition has got this far, less the lateness allowed. A partition with no
// events yet, nor a marker, holds it back.
func (w *windows) watermark() int64 {
	return slices.Min(w.Latest) - w.lateness
}

// ripe takes the windows that end by the watermark, earliest first. An event
// that is not late is no earlier than the watermark, so it never belongs to a
// window already taken. That makes the order of all results, and so each one's
// number, the same on every run.
func (w *windows) ripe() []output {
	var out []output
	for mark := w.watermark(); w.due.Len() > 0; {
		id, _ := w.due.Pop()
		if id.End > mark {
			w.due.Push(id)
			break
		}
		w.Emitted++
		out = append(out, output{id.Key, *w.results[id], w.Emitted})
		delete(w.results, id)
	}
	return out
}

// ANCHOR_END: add
