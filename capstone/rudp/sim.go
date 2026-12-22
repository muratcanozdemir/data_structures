package rudp

import (
	"cmp"
	"errors"
	"math/rand/v2"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/heap"
)

// Link is a simulated network path between two ends.
type Link struct {
	Rate  float64       // bytes a second, in the direction of the data; zero: unlimited
	Delay time.Duration // one way
	Queue int           // packets the bottleneck holds before dropping; zero: unlimited
	// Loss, Reorder and Duplicate are chances for each packet, either way.
	Loss, Reorder, Duplicate float64
}

// Run is what a simulated transfer did.
type Run struct {
	Took          time.Duration // of simulated time, until all had arrived
	Retransmitted uint64        // segments
	Dropped       uint64        // packets, at random or by a full queue
	Queued        time.Duration // mean wait at the bottleneck
}

type flying struct {
	at    time.Duration
	order uint64
	to    int
	data  []byte
}

// Wire is a simulated Link with what is on it: packets between end 0 and end 1,
// in simulated time. It is for simulating protocols; the data is taken to go
// from 0 to 1, and only that way is the rate limited.
type Wire struct {
	link      Link
	rng       *rand.Rand
	packets   *heap.Heap[flying] // earliest first
	order     uint64
	free      time.Duration   // when the bottleneck has sent all it holds
	waiting   []time.Duration // when each packet in the queue leaves it
	carried   uint64
	dropped   uint64
	queuedFor time.Duration
}

// NewWire makes an empty wire. The same seed treats the same packets alike.
func NewWire(link Link, seed uint64) *Wire {
	return &Wire{link: link, rng: rand.New(rand.NewPCG(seed, 7)), packets: heap.New(func(a, b flying) bool {
		return a.at < b.at || (a.at == b.at && a.order < b.order)
	})}
}

// Send puts a packet on the wire at end from. The wire keeps data.
func (w *Wire) Send(from int, now time.Duration, data []byte) {
	link, leaves := w.link, now
	if from == 0 && link.Rate > 0 {
		for len(w.waiting) > 0 && w.waiting[0] <= now {
			w.waiting = w.waiting[1:]
		}
		if link.Queue > 0 && len(w.waiting) >= link.Queue {
			w.dropped++
			return
		}
		start := max(now, w.free)
		w.free = start + time.Duration(float64(len(data))/link.Rate*float64(time.Second))
		leaves = w.free
		w.waiting = append(w.waiting, leaves)
		w.queuedFor += start - now
		w.carried++
	}
	if w.rng.Float64() < link.Loss {
		w.dropped++
		return
	}
	copies := 1
	if w.rng.Float64() < link.Duplicate {
		copies = 2
	}
	for range copies {
		at := leaves + link.Delay
		if w.rng.Float64() < link.Reorder {
			at += time.Duration(w.rng.Int64N(int64(link.Delay) + 1))
		}
		w.order++
		w.packets.Push(flying{at, w.order, 1 - from, data})
	}
}

// Next is when the next packet arrives, if any is on the way.
func (w *Wire) Next() (time.Duration, bool) {
	first, ok := w.packets.Pop()
	if ok {
		w.packets.Push(first)
	}
	return first.at, ok
}

// Arrive takes a packet that has arrived by now: the end it is for, and it.
func (w *Wire) Arrive(now time.Duration) (to int, data []byte, ok bool) {
	if at, any := w.Next(); !any || at > now {
		return 0, nil, false
	}
	first, _ := w.packets.Pop()
	return first.to, first.data, true
}

// Dropped is the packets lost, at random or by a full queue.
func (w *Wire) Dropped() uint64 { return w.dropped }

// Queued is the mean wait at the bottleneck.
func (w *Wire) Queued() time.Duration { return w.queuedFor / time.Duration(max(1, w.carried)) }

// Simulate sends data from one end to the other across a link, in simulated
// time, and returns what arrived. The same seed gives the same run.
func Simulate(link Link, control func() Controller, data []byte, seed uint64) ([]byte, Run, error) {
	ends := [2]*machine{newMachine(1, control(), true), newMachine(1, control(), false)}
	wire := NewWire(link, seed)
	var now time.Duration
	var run Run
	var received []byte
	buffer := make([]byte, 64<<10)
	written := 0

	transmit := func(from int, p packet) { wire.Send(from, now, p.encode()) }

	for steps := 0; steps < 50_000_000; steps++ {
		written += ends[0].write(data[written:])
		if written == len(data) {
			ends[0].close()
		}
		for i, end := range ends {
			for _, p := range end.send(now) {
				transmit(i, p)
			}
			if end.err != nil {
				return received, run, end.err
			}
		}
		for {
			n, eof := ends[1].read(buffer)
			received = append(received, buffer[:n]...)
			if eof {
				run.Took, run.Retransmitted = now, ends[0].retransmitted
				run.Dropped, run.Queued = wire.Dropped(), wire.Queued()
				return received, run, nil
			}
			if n == 0 {
				break
			}
		}
		if ends[1].ackDue {
			continue // reading opened the window
		}
		// Move to the next thing that happens.
		next := min(ends[0].wake(), ends[1].wake())
		if at, ok := wire.Next(); ok {
			next = min(next, at)
		}
		if next == never {
			break
		}
		now = max(now, next)
		for {
			to, data, ok := wire.Arrive(now)
			if !ok {
				break
			}
			p, err := decode(data)
			if err != nil {
				return received, run, err
			}
			end := ends[to]
			end.receive(now, p)
			for _, reply := range end.send(now) {
				transmit(to, reply)
			}
		}
	}
	return received, run, cmp.Or(ends[0].err, errors.New("rudp: the transfer never finished"))
}
