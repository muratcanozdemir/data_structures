package quicmux

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/rudp"
)

func TestPacketRoundTrip(t *testing.T) {
	p := packet{id: 7, number: 99, hello: true, ping: true, close: true, acked: []span{{5, 9}, {1, 2}},
		maxData: 1 << 30, maxStream: []streamLimit{{3, 500}},
		chunks: []chunk{{stream: 2, offset: 10, data: []byte("abc")}, {stream: 4, offset: 0, fin: true}}}
	b := p.encode()
	if len(b) != p.size() {
		t.Fatal(len(b), p.size())
	}
	got, err := decode(b)
	if err != nil || !slices.Equal(got.encode(), b) {
		t.Fatal(err)
	}
}

func FuzzDecode(f *testing.F) {
	f.Add((&packet{id: 1, acked: []span{{1, 2}}, chunks: []chunk{{data: []byte("x"), fin: true}}}).encode())
	f.Add((&packet{maxData: 1, maxStream: []streamLimit{{1, 1}}, hello: true}).encode())
	f.Fuzz(func(t *testing.T, b []byte) {
		p, err := decode(b)
		if err != nil {
			return
		}
		// What was accepted can be given to a connection without harm.
		m := newMachine(p.id, rudp.Reno(), false)
		// With something to say, on the first stream of each end.
		m.chunk(chunk{stream: 0})
		s, _ := m.open()
		s.write([]byte("data"))
		m.receive(time.Second, p)
		m.send(time.Second)
	})
}

func TestMalformed(t *testing.T) {
	good := (&packet{}).encode()
	for _, frames := range [][]byte{
		{99}, {frameAck}, {frameAck, 200}, {frameAck, 1}, {frameAck, 1, 0, 0, 0, 0, 0, 0, 0, 1, 0, 0, 0, 0, 0, 0, 0, 1},
		{frameMaxData}, {frameMaxStreamData}, {frameStream}, {frameStream, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 9, 0},
		make([]byte, maxPacket),
	} {
		if _, err := decode(append(slices.Clone(good), frames...)); err == nil {
			t.Error(frames[:min(len(frames), 20)])
		}
	}
	if _, err := decode(nil); err == nil {
		t.Error("nothing")
	}
}

// A limit may be any number the field holds: none of them stops the sending.
func TestHugeLimits(t *testing.T) {
	const huge = ^uint64(0)
	m := newMachine(1, rudp.Reno(), true)
	s, err := m.open()
	if err != nil {
		t.Fatal(err)
	}
	m.receive(0, packet{id: 1, maxData: huge, maxStream: []streamLimit{{s.id, huge}}})
	s.write([]byte("data"))
	sent := m.send(0)
	if len(sent) == 0 || len(sent[0].chunks) != 1 || string(sent[0].chunks[0].data) != "data" {
		t.Fatal(sent, m.err)
	}
}

// A peer that breaks the rules is broken off, not obliged.
func TestProtocolViolations(t *testing.T) {
	data := []byte("x")
	for name, chunks := range map[string][]chunk{
		"beyond the stream's window": {{stream: 0, offset: streamWindow, data: data}},
		"a stream we never opened":   {{stream: 1, data: data}},
		"too many streams":           {{stream: 8 * maxStreams, data: data}},
		"past the end":               {{stream: 0, fin: true}, {stream: 0, offset: 5, data: data}},
		"two ends":                   {{stream: 0, offset: 3, fin: true}, {stream: 0, offset: 4, fin: true}},
		"an end before the data":     {{stream: 0, offset: 8, data: data}, {stream: 0, offset: 2, fin: true}},
		"beyond the connection's window": {
			{stream: 0, offset: streamWindow - 1, data: data}, {stream: 2, offset: streamWindow - 1, data: data},
			{stream: 4, offset: streamWindow - 1, data: data}, {stream: 6, offset: streamWindow - 1, data: data},
			{stream: 8, data: data}},
	} {
		m := newMachine(1, rudp.Reno(), false)
		for i, c := range chunks {
			m.receive(0, packet{id: 1, number: uint64(i), chunks: []chunk{c}})
		}
		if !errors.Is(m.err, errProtocol) {
			t.Error(name, m.err)
		}
	}
}

// However a stream's chunks overlap and repeat, its bytes come out once and in
// order.
func TestReassembly(t *testing.T) {
	want := message(1, 100)
	s := newStream(0)
	for _, c := range [][2]int{{50, 60}, {55, 70}, {50, 55}, {90, 100}, {0, 10}, {5, 30}, {0, 10}, {30, 52}, {65, 95}} {
		s.accept(chunk{offset: uint64(c[0]), data: want[c[0]:c[1]]})
	}
	s.accept(chunk{offset: 100, fin: true})
	if !slices.Equal(s.ready, want) || !s.ended || s.end != 100 {
		t.Fatal(len(s.ready), s.end)
	}
}

func TestPacketNumbers(t *testing.T) {
	m := newMachine(1, rudp.Reno(), false)
	for _, n := range []uint64{5, 3, 4, 9, 0} {
		if !m.note(n) || m.note(n) {
			t.Fatal(n, m.received)
		}
	}
	if !slices.Equal(m.received, []span{{9, 10}, {3, 6}, {0, 1}}) {
		t.Fatal(m.received)
	}
	// Only so many runs are kept, and what is older counts as seen.
	for n := range uint64(3 * maxRanges) {
		m.note(100 + 2*n)
	}
	if len(m.received) != maxRanges || m.note(1) {
		t.Fatal(m.received)
	}
}

func TestLimitsAndTimers(t *testing.T) {
	m := newMachine(1, rudp.Reno(), true)
	for range maxStreams {
		if _, err := m.open(); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := m.open(); err == nil {
		t.Error("more streams than allowed")
	}
	// A quiet connection is kept up by the one who opened it, and given up
	// after long silence.
	m.established = true
	if sent := m.send(keepAlive); len(sent) != 1 || !sent[0].ping {
		t.Error(sent)
	}
	m.send(idleLimit)
	if !errors.Is(m.err, errGone) || m.wake() != never {
		t.Error(m.err)
	}
}
