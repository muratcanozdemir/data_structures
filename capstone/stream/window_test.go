package stream

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/muratcanozdemir/data_structures/capstone/broker"
)

func message(offset uint64, key string, time, value int64) broker.Message {
	return broker.Message{Offset: offset, Key: key, Value: fmt.Sprintf(`{"time":%d,"value":%d}`, time, value)}
}

func empty(partitions int) state {
	s := state{Offsets: make([]uint64, partitions)}
	for range partitions {
		s.Latest = append(s.Latest, -1)
	}
	return s
}

func TestWindows(t *testing.T) {
	w := newWindows(10, 5, 3, empty(2))
	var got []string
	feed := func(partition int, key string, time, value int64) {
		w.add(partition, message(w.Offsets[partition], key, time, value), "test")
		for _, o := range w.ripe() {
			r := o.Result
			got = append(got, fmt.Sprintf("%d %s [%d,%d) %d %d %d %d", o.Number, o.Key, r.Start, r.End, r.Count, r.Sum, r.Min, r.Max))
		}
	}
	feed(0, "a", 7, 1) // in [0,10) and [5,15)
	feed(0, "a", 8, 5)
	feed(0, "b", 30, 2) // far ahead, but partition 1 has said nothing
	if got != nil {
		t.Fatal("a partition with no events did not hold the watermark back:", got)
	}
	feed(1, "a", 13, -4) // watermark 10
	feed(0, "a", 26, 9)  // 30-3 = 27 is the oldest partition 0 now takes
	feed(1, "a", 40, 0)
	want := []string{
		"1 a [0,10) 2 6 1 5",
		"2 a [5,15) 3 2 -4 5",
		"3 a [10,20) 1 -4 -4 -4",
	}
	if !slices.Equal(got, want) || w.Late != 1 {
		t.Fatalf("late %d\n%q", w.Late, got)
	}
	w.add(0, broker.Message{Offset: 4, Value: "not an event"}, "test")
	w.add(0, broker.Message{Offset: 5, Value: `{"time":-1,"value":1}`}, "test")
	if w.Bad != 2 || w.Offsets[0] != 6 {
		t.Fatal(w.Bad, w.Offsets)
	}
}

// However the partitions are interleaved, and wherever the state is saved and
// restored, the same results come out in the same order.
func TestOrderOfPartitionsDoesNotMatter(t *testing.T) {
	const partitions = 3
	rng := rand.New(rand.NewPCG(1, 2))
	logs := make([][]broker.Message, partitions)
	for p := range logs {
		now := int64(0)
		for i := range 300 {
			now += rng.Int64N(20)
			logs[p] = append(logs[p], message(uint64(i), fmt.Sprint("k", rng.IntN(4)), max(0, now-rng.Int64N(80)), rng.Int64N(100)))
		}
	}
	run := func() (out []output, late uint64) {
		w := newWindows(100, 25, 40, empty(partitions))
		for {
			var left []int
			for p := range logs {
				if int(w.Offsets[p]) < len(logs[p]) {
					left = append(left, p)
				}
			}
			if len(left) == 0 {
				return out, w.Late
			}
			p := left[rng.IntN(len(left))]
			w.add(p, logs[p][w.Offsets[p]], "test")
			out = append(out, w.ripe()...)
			if rng.IntN(50) == 0 {
				data, err := json.Marshal(w.checkpoint())
				if err != nil {
					t.Fatal(err)
				}
				var saved state
				if err := json.Unmarshal(data, &saved); err != nil {
					t.Fatal(err)
				}
				w = newWindows(100, 25, 40, saved)
			}
		}
	}
	first, late := run()
	if len(first) < 50 || late == 0 {
		t.Fatal("too little happened to tell", len(first), late)
	}
	for range 20 {
		if again, lateAgain := run(); !slices.Equal(again, first) || lateAgain != late {
			t.Fatal("two runs over the same logs differ")
		}
	}
}

// A marker moves a quiet partition on without being counted, but only for the
// job that wrote it.
func TestMarker(t *testing.T) {
	w := newWindows(10, 10, 0, empty(2))
	w.add(0, message(0, "a", 3, 1), "test")
	w.add(0, message(1, "a", 25, 1), "test")
	w.add(1, broker.Message{Offset: 0, Value: `{"idle":"other","time":25}`}, "test")
	if got := w.ripe(); got != nil {
		t.Fatal("another job's marker was heeded:", got)
	}
	w.add(1, broker.Message{Offset: 1, Value: `{"idle":"test","time":25}`}, "test")
	got := w.ripe()
	if len(got) != 1 || got[0].Result.End != 10 || got[0].Result.Count != 1 || w.Bad != 0 || w.Offsets[1] != 2 {
		t.Fatalf("%+v, bad %d", got, w.Bad)
	}
	// What comes later to that partition is judged against the marker.
	w.add(1, message(2, "a", 24, 1), "test")
	if w.Late != 1 {
		t.Error("late:", w.Late)
	}
}

func TestEventsOfAnotherFormatAreNotCounted(t *testing.T) {
	w := newWindows(10, 10, 0, state{Offsets: []uint64{0}, Latest: []int64{-1}})
	for offset, format := range []string{"", eventFormat, "event/2"} {
		m := message(uint64(offset), "k", 1, 1)
		m.Headers = map[string]string{broker.FormatHeader: format}
		w.add(0, m, "test")
	}
	if w.Bad != 1 || w.results[windowID{10, "k"}].Count != 2 {
		t.Fatal(w.Bad, w.results)
	}
}
