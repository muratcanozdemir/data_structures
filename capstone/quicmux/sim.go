package quicmux

import (
	"bytes"
	"errors"
	"fmt"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/rudp"
)

// Workload is messages from one end to the other, one every Every.
type Workload struct {
	Messages int
	Size     int // bytes of each
	Every    time.Duration
	// OneStream sends them all down one stream, one after another, as they
	// would go over TCP. Otherwise each has a stream of its own.
	OneStream bool
}

// Result is what a simulated run did.
type Result struct {
	Waits   []time.Duration // for each message, from being written to being whole
	Resent  uint64          // pieces
	Dropped uint64          // packets
}

// message is the bytes of one, which the receiver checks.
func message(i, size int) []byte {
	out := make([]byte, size)
	for j := range out {
		out[j] = byte(i*31 + j)
	}
	return out
}

// Simulate runs a workload across a link, in simulated time. The same seed
// gives the same run.
func Simulate(link rudp.Link, control func() rudp.Controller, w Workload, seed uint64) (Result, error) {
	if w.Messages < 1 || w.Size < 1 || w.Size > sendBuffer || w.Messages > maxStreams || w.Every < 0 {
		return Result{}, fmt.Errorf("quicmux: cannot run %+v", w)
	}
	ends := [2]*machine{newMachine(1, control(), true), newMachine(1, control(), false)}
	wire := rudp.NewWire(link, seed)
	var now time.Duration
	result := Result{Waits: make([]time.Duration, w.Messages)}

	written := 0
	unsent := map[*stream][]byte{} // what has not fitted into a send buffer
	var single *stream
	// The receiver's side: how much of each message has been read.
	var receiving []*stream
	heard := map[uint32][]byte{}
	var all []byte
	done := 0
	buffer := make([]byte, 64<<10)
	complete := func(i int, data []byte) error {
		if !bytes.Equal(data, message(i, w.Size)) {
			return fmt.Errorf("quicmux: message %d arrived wrong", i)
		}
		result.Waits[i] = now - time.Duration(i)*w.Every
		done++
		return nil
	}

	for steps := 0; steps < 10_000_000; steps++ {
		// Write the messages that are due.
		for ; written < w.Messages && time.Duration(written)*w.Every <= now; written++ {
			s := single
			if s == nil {
				var err error
				if s, err = ends[0].open(); err != nil {
					return result, err
				}
				if w.OneStream {
					single = s
				}
			}
			unsent[s] = append(unsent[s], message(written, w.Size)...)
		}
		// Streams in the order they were opened, so that runs repeat.
		for _, id := range ends[0].order {
			s := ends[0].streams[id]
			unsent[s] = unsent[s][s.write(unsent[s]):]
			if len(unsent[s]) == 0 && (!w.OneStream || written == w.Messages) {
				s.closed = true
			}
		}
		// Read what has arrived.
		receiving = append(receiving, ends[1].accept...)
		ends[1].accept = nil
		for _, s := range receiving {
			for n := ends[1].read(s, buffer); n > 0; n = ends[1].read(s, buffer) {
				if w.OneStream {
					all = append(all, buffer[:n]...)
					for done < w.Messages && len(all) >= w.Size {
						if err := complete(done, all[:w.Size]); err != nil {
							return result, err
						}
						all = all[w.Size:]
					}
					continue
				}
				heard[s.id] = append(heard[s.id], buffer[:n]...)
				if len(heard[s.id]) == w.Size {
					if err := complete(int(s.id/2), heard[s.id]); err != nil {
						return result, err
					}
				}
			}
		}
		if done == w.Messages {
			result.Resent, result.Dropped = ends[0].resent, wire.Dropped()
			return result, nil
		}
		// Send, after reading, so that new limits go out.
		for i, end := range ends {
			for _, p := range end.send(now) {
				wire.Send(i, now, p.encode())
			}
			if end.err != nil {
				return result, end.err
			}
		}
		// Move to the next thing that happens.
		next := min(ends[0].wake(), ends[1].wake())
		if at, ok := wire.Next(); ok {
			next = min(next, at)
		}
		if written < w.Messages {
			next = min(next, time.Duration(written)*w.Every)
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
				return result, err
			}
			ends[to].receive(now, p)
			for _, reply := range ends[to].send(now) {
				wire.Send(to, now, reply.encode())
			}
		}
	}
	return result, errors.New("quicmux: the run never finished")
}
