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

// events are the packets on the wire, earliest first.
type events struct{ *heap.Heap[flying] }

func newEvents() events {
	return events{heap.New(func(a, b flying) bool {
		return a.at < b.at || (a.at == b.at && a.order < b.order)
	})}
}

func (e events) peek() (flying, bool) {
	first, ok := e.Pop()
	if ok {
		e.Push(first)
	}
	return first, ok
}

// Simulate sends data from one end to the other across a link, in simulated
// time, and returns what arrived. The same seed gives the same run.
func Simulate(link Link, control func() Controller, data []byte, seed uint64) ([]byte, Run, error) {
	rng := rand.New(rand.NewPCG(seed, 7))
	ends := [2]*machine{newMachine(1, control(), true), newMachine(1, control(), false)}
	wire := newEvents()
	var now, free time.Duration // free: when the bottleneck has sent all it holds
	var order, carried uint64
	var run Run
	var queued time.Duration
	var waiting []time.Duration // when each packet in the queue leaves it
	var received []byte
	buffer := make([]byte, 64<<10)
	written := 0

	transmit := func(from int, p packet) {
		encoded := p.encode()
		leaves := now
		if from == 0 && link.Rate > 0 {
			for len(waiting) > 0 && waiting[0] <= now {
				waiting = waiting[1:]
			}
			if link.Queue > 0 && len(waiting) >= link.Queue {
				run.Dropped++
				return
			}
			start := max(now, free)
			free = start + time.Duration(float64(len(encoded))/link.Rate*float64(time.Second))
			leaves = free
			waiting = append(waiting, leaves)
			queued += start - now
			carried++
		}
		if rng.Float64() < link.Loss {
			run.Dropped++
			return
		}
		copies := 1
		if rng.Float64() < link.Duplicate {
			copies = 2
		}
		for range copies {
			at := leaves + link.Delay
			if rng.Float64() < link.Reorder {
				at += time.Duration(rng.Int64N(int64(link.Delay) + 1))
			}
			order++
			wire.Push(flying{at, order, 1 - from, encoded})
		}
	}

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
				run.Queued = queued / time.Duration(max(1, carried))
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
		if first, ok := wire.peek(); ok {
			next = min(next, first.at)
		}
		if next == never {
			break
		}
		now = max(now, next)
		for {
			first, ok := wire.peek()
			if !ok || first.at > now {
				break
			}
			wire.Pop()
			p, err := decode(first.data)
			if err != nil {
				return received, run, err
			}
			end := ends[first.to]
			end.receive(now, p)
			for _, reply := range end.send(now) {
				transmit(first.to, reply)
			}
		}
	}
	return received, run, cmp.Or(ends[0].err, errors.New("rudp: the transfer never finished"))
}
