package quicmux

import "github.com/muratcanozdemir/data_structures/capstone/heap"

const (
	streamWindow = 256 << 10 // bytes of a stream that may be unread
	connWindow   = 1 << 20   // and of all streams together
	sendBuffer   = 256 << 10 // bytes of a stream held before they are sent
)

// stream is one end's state of a stream: what it is sending and what it is
// receiving, which do not depend on one another.
type stream struct {
	id uint32

	// Sending.
	pending []byte  // written and not yet in any packet
	again   []chunk // lost, to be sent again
	offset  uint64  // of pending[0]
	limit   uint64  // the peer takes nothing at or beyond this
	closed  bool    // no more will be written
	finSent bool    // the end has been put in a chunk
	unacked int     // chunks sent and not yet acknowledged, lost ones too

	// Receiving.
	early   *heap.Heap[chunk] // chunks beyond a gap, lowest first
	seen    map[uint64]int    // the lengths held at each offset in early
	ready   []byte            // in order and not yet read
	read    uint64            // bytes the application has taken
	got     uint64            // read plus len(ready)
	highest uint64            // beyond the furthest byte seen
	offered uint64            // the limit last told to the peer
	end     uint64            // the stream's length, once known
	ended   bool              // end is known
	tell    bool              // a new limit is to be sent
}

func newStream(id uint32) *stream {
	return &stream{id: id, limit: streamWindow, offered: streamWindow, seen: map[uint64]int{},
		early: heap.New(func(a, b chunk) bool { return a.offset < b.offset })}
}

// eof reports whether all the peer sent has been read.
func (s *stream) eof() bool { return s.ended && s.read == s.end }

// sent reports whether all that was written has arrived.
func (s *stream) sent() bool {
	return s.closed && s.finSent && s.unacked == 0
}

// ANCHOR: reassemble

// accept takes a chunk, which may repeat or overlap others, and moves what is
// now in order to where it can be read. Only this stream waits for its gaps.
func (s *stream) accept(c chunk) {
	end := c.offset + uint64(len(c.data))
	if c.fin {
		s.end, s.ended = end, true
	}
	if length, ok := s.seen[c.offset]; end <= s.got || ok && length >= len(c.data) {
		return
	}
	s.seen[c.offset] = len(c.data)
	s.early.Push(c)
	for {
		next, ok := s.early.Pop()
		if !ok {
			return
		}
		if next.offset > s.got {
			s.early.Push(next)
			return
		}
		delete(s.seen, next.offset)
		if end := next.offset + uint64(len(next.data)); end > s.got {
			s.ready = append(s.ready, next.data[s.got-next.offset:]...)
			s.got = end
		}
	}
}

// ANCHOR_END: reassemble
