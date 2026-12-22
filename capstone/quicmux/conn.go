package quicmux

import (
	"errors"
	"slices"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/rudp"
)

const (
	packetThreshold = 3 // later packets acknowledged before one is lost
	minTimeout      = 200 * time.Millisecond
	maxTimeout      = 10 * time.Second
	firstTimeout    = time.Second
	attempts        = 10   // probes in a row before the peer is taken to be gone
	maxStreams      = 1000 // that one end may have open at once
	keepAlive       = 10 * time.Second
	idleLimit       = 30 * time.Second // of silence before the peer is given up
	maxSent         = 8192             // packets awaiting acknowledgement
	never           = time.Duration(1<<63 - 1)
)

var (
	// ErrClosed means the connection was closed, here or by the peer.
	ErrClosed   = errors.New("quicmux: connection closed")
	errGone     = errors.New("quicmux: peer stopped answering")
	errProtocol = errors.New("quicmux: the peer broke the protocol")
)

// record is a packet sent and not yet settled.
type record struct {
	number      uint64
	at          time.Duration
	chunks      []chunk
	maxData     bool
	maxStream   []uint32
	delivered   uint64 // packets delivered when it left, to measure the rate
	deliveredAt time.Duration
	idle        bool // sent when there was nothing more to send
}

// machine is one end of a connection, as a state machine with no goroutine,
// clock or socket. Packets and the time are handed to it, and it says what to
// send and when it next wants to be asked.
type machine struct {
	id      uint32
	opener  bool
	control rudp.Controller
	err     error
	// established is set by the first packet from the peer.
	established bool
	closing     bool // a CLOSE is to be sent

	streams map[uint32]*stream
	order   []uint32 // of the streams, for taking turns
	turn    int
	next    uint32    // the next stream to open here
	theirs  uint32    // the number of streams the peer has opened
	accept  []*stream // opened by the peer and not yet taken

	// Sending.
	number       uint64 // of the next packet
	sent         []*record
	largest      uint64 // the largest acknowledged
	anyAck       bool
	recovery     uint64 // losses of packets before this are already answered
	delivered    uint64
	deliveredAt  time.Duration
	srtt, rttvar time.Duration
	lossAt       time.Duration // when a packet will be old enough to call lost
	heard        time.Duration // when the peer last did
	lastSent     time.Duration // of the last packet wanting an answer
	probes       int           // in a row, unanswered
	probe        bool          // send one packet whatever the window says
	paceAt       time.Duration

	// Flow control of all streams together.
	peerMax uint64 // the peer takes no more than this many bytes in all
	used    uint64 // bytes of streams put into chunks
	offered uint64 // what the peer may send in all
	arrived uint64 // the sum of the streams' highest offsets
	taken   uint64 // bytes the application has read
	tellMax bool

	// Receiving.
	received []span // packet numbers, newest first
	ackDue   bool

	resent uint64
}

func newMachine(id uint32, control rudp.Controller, opener bool) *machine {
	m := &machine{id: id, control: control, opener: opener, streams: map[uint32]*stream{},
		peerMax: connWindow, offered: connWindow, lossAt: never, paceAt: never}
	// The one who opened the connection numbers streams evenly, the other oddly.
	if !opener {
		m.next = 1
	}
	return m
}

func (m *machine) add(id uint32) *stream {
	s := newStream(id)
	m.streams[id] = s
	m.order = append(m.order, id)
	return s
}

// open makes a new stream. The peer learns of it from its first frame.
func (m *machine) open() (*stream, error) {
	if m.err != nil {
		return nil, m.err
	}
	own := 0
	for id := range m.streams {
		if id%2 == m.next%2 {
			own++
		}
	}
	if own >= maxStreams {
		return nil, errors.New("quicmux: too many streams")
	}
	s := m.add(m.next)
	m.next += 2
	return s, nil
}

// write takes as much of b as there is room for.
func (s *stream) write(b []byte) int {
	n := min(len(b), sendBuffer-len(s.pending))
	s.pending = append(s.pending, b[:n]...)
	return n
}

// read copies out what has arrived in order, and lets the peer send more.
func (m *machine) read(s *stream, b []byte) int {
	n := copy(b, s.ready)
	s.ready = s.ready[n:]
	s.read += uint64(n)
	m.taken += uint64(n)
	// ANCHOR: flow
	// A new limit is told when half of the last is used up.
	if !s.ended && s.offered-s.read < streamWindow/2 {
		s.offered, s.tell = s.read+streamWindow, true
	}
	if m.offered-m.taken < connWindow/2 {
		m.offered, m.tellMax = m.taken+connWindow, true
	}
	// ANCHOR_END: flow
	m.retire(s)
	return n
}

// retire forgets a stream that is over in both directions.
func (m *machine) retire(s *stream) {
	if s.sent() && s.eof() {
		delete(m.streams, s.id)
		m.order = slices.DeleteFunc(m.order, func(id uint32) bool { return id == s.id })
	}
}

func (m *machine) fail(err error) {
	if m.err == nil {
		m.err = err
	}
}

// close ends the connection at once, telling the peer if it can.
func (m *machine) close() {
	if m.err == nil {
		m.closing = true
		m.fail(ErrClosed)
	}
}

// ANCHOR: receive

// receive takes a packet that has arrived.
func (m *machine) receive(now time.Duration, p packet) {
	if m.err != nil || p.id != m.id || !m.note(p.number) {
		return // not for this connection, or seen before
	}
	m.established, m.heard = true, now
	if p.close {
		m.fail(ErrClosed)
		return
	}
	if p.eliciting() {
		m.ackDue = true
	}
	m.acknowledged(now, p.acked)
	m.peerMax = max(m.peerMax, p.maxData)
	for _, l := range p.maxStream {
		if s := m.streams[l.stream]; s != nil {
			s.limit = max(s.limit, l.limit)
		}
	}
	for _, c := range p.chunks {
		m.chunk(c)
	}
}

// ANCHOR_END: receive

// chunk gives a piece of a stream to the stream it belongs to, opening it if
// the peer has just done so.
func (m *machine) chunk(c chunk) {
	s := m.streams[c.stream]
	if theirs := c.stream%2 != m.next%2; theirs {
		// Opening a stream opens all the peer's streams before it, whose first
		// frames may still be on the way.
		for n := c.stream / 2; m.theirs <= n; m.theirs++ {
			// Room for the peer's limit and our own, and some that one end
			// has forgotten and the other not yet.
			if len(m.streams) >= 4*maxStreams {
				m.fail(errProtocol)
				return
			}
			s = m.add(2*m.theirs + c.stream%2)
			m.accept = append(m.accept, s)
		}
		s = m.streams[c.stream]
	} else if c.stream >= m.next {
		m.fail(errProtocol) // a stream of ours that we never opened
		return
	}
	if s == nil {
		return // over and forgotten
	}
	end := c.offset + uint64(len(c.data))
	grew := end - min(end, s.highest)
	// The peer keeps to the limits or is broken off: they are what bounds the
	// memory a connection can be made to hold.
	if end > s.offered || m.arrived+grew > m.offered || s.ended && (end > s.end || c.fin && end != s.end) || c.fin && end < s.highest {
		m.fail(errProtocol)
		return
	}
	s.highest += grew
	m.arrived += grew
	s.accept(c)
	m.retire(s)
}

// note records a packet number, and reports whether it is new.
func (m *machine) note(n uint64) bool {
	i := 0
	for i < len(m.received) && n < m.received[i].first {
		i++
	}
	if i < len(m.received) && n < m.received[i].end {
		return false
	}
	// Older than all that is remembered: as good as seen.
	if i == maxRanges {
		return false
	}
	above := i > 0 && m.received[i-1].first == n+1
	below := i < len(m.received) && m.received[i].end == n
	switch {
	case above && below:
		m.received[i-1].first = m.received[i].first
		m.received = slices.Delete(m.received, i, i+1)
	case above:
		m.received[i-1].first = n
	case below:
		m.received[i].end = n + 1
	default:
		m.received = slices.Insert(m.received, i, span{n, n + 1})
		m.received = m.received[:min(len(m.received), maxRanges)]
	}
	return true
}

// ANCHOR: loss

// acknowledged settles the packets the peer says it has, then those that must
// be given up. Since no number is used twice, an acknowledgement says exactly
// which sending arrived, and the round trip it took.
func (m *machine) acknowledged(now time.Duration, spans []span) {
	var newest *record
	count := 0
	m.sent = slices.DeleteFunc(m.sent, func(r *record) bool {
		for _, s := range spans {
			if r.number >= s.first && r.number < s.end {
				count++
				m.arrivedAt(r)
				if newest == nil || r.number > newest.number {
					newest = r
				}
				return true
			}
		}
		return false
	})
	if newest == nil {
		return
	}
	m.probes = 0
	m.largest, m.anyAck = max(m.largest, newest.number), true
	rtt := max(now-newest.at, time.Microsecond)
	if m.srtt == 0 {
		m.srtt, m.rttvar = rtt, rtt/2
	} else {
		m.rttvar += ((m.srtt - rtt).Abs() - m.rttvar) / 4
		m.srtt += (rtt - m.srtt) / 8
	}
	m.delivered += uint64(count)
	m.deliveredAt = now
	rate := 0.0
	if took := now - newest.deliveredAt; took > 0 {
		rate = float64(m.delivered-newest.delivered) / took.Seconds()
	}
	m.lost(now)
	m.control.Ack(rudp.Sample{Now: now, RTT: rtt, Acked: count, InFlight: len(m.sent),
		Delivered: m.delivered, Sent: newest.delivered, Rate: rate, Idle: newest.idle})
}

// lost gives up packets that later ones have overtaken: by three, or by time
// (RFC 9002). What they carried will be sent in new packets.
func (m *machine) lost(now time.Duration) {
	m.lossAt = never
	if !m.anyAck {
		return
	}
	late := m.srtt + m.srtt/8
	congested := false
	m.sent = slices.DeleteFunc(m.sent, func(r *record) bool {
		switch {
		case r.number > m.largest:
			return false
		case m.largest-r.number >= packetThreshold || now-r.at >= late:
			m.requeue(r)
			congested = congested || r.number >= m.recovery
			return true
		}
		m.lossAt = min(m.lossAt, r.at+late)
		return false
	})
	if congested {
		m.recovery = m.number
		m.control.Loss(len(m.sent))
	}
}

// ANCHOR_END: loss

// arrivedAt settles what a packet carried.
func (m *machine) arrivedAt(r *record) {
	for _, c := range r.chunks {
		if s := m.streams[c.stream]; s != nil {
			s.unacked--
			m.retire(s)
		}
	}
}

func (m *machine) requeue(r *record) {
	for _, c := range r.chunks {
		if s := m.streams[c.stream]; s != nil {
			s.again = append(s.again, c)
		}
	}
	// A limit is not sent again as it was: the newest is sent.
	m.tellMax = m.tellMax || r.maxData
	for _, id := range r.maxStream {
		if s := m.streams[id]; s != nil {
			s.tell = true
		}
	}
}

// timeout is how long to wait for an answer before probing.
func (m *machine) timeout() time.Duration {
	wait := firstTimeout
	if m.srtt > 0 {
		wait = max(minTimeout, m.srtt+4*m.rttvar)
	}
	return min(wait<<m.probes, maxTimeout)
}

// expire acts on timers that have run out.
func (m *machine) expire(now time.Duration) {
	if now >= m.heard+idleLimit {
		m.fail(errGone)
		return
	}
	// The one who opened keeps a quiet connection open.
	if m.opener && len(m.sent) == 0 && now >= m.lastSent+keepAlive {
		m.probe = true
	}
	if now >= m.lossAt {
		m.lost(now)
	}
	if len(m.sent) > 0 && now >= m.lastSent+m.timeout() {
		if m.probes++; m.probes > attempts {
			m.fail(errGone)
			return
		}
		// Nothing has come back. Send what the oldest packet carried once
		// more, or at least something to be answered.
		r := m.sent[0]
		m.sent = m.sent[1:]
		m.requeue(r)
		m.probe = true
		if m.probes == 2 {
			m.control.Timeout()
		}
	}
}

// wake is when the machine next wants to be asked.
func (m *machine) wake() time.Duration {
	if m.err != nil {
		return never
	}
	next := min(m.lossAt, m.paceAt, m.heard+idleLimit)
	if len(m.sent) > 0 {
		next = min(next, m.lastSent+m.timeout())
	} else if m.opener {
		next = min(next, m.lastSent+keepAlive)
	}
	return next
}

// ANCHOR: fill

// fill puts into a packet what there is room for: new limits, and then pieces
// of streams, one from each in turn so that none waits for another to finish.
// Lost pieces of a stream go before its new ones.
func (m *machine) fill(p *packet, r *record) {
	room := func() int { return maxPacket - p.size() }
	if m.tellMax {
		p.maxData, r.maxData, m.tellMax = m.offered, true, false
	}
	for _, id := range m.order {
		if s := m.streams[id]; s.tell && room() >= 13 {
			p.maxStream = append(p.maxStream, streamLimit{id, s.offered})
			r.maxStream = append(r.maxStream, id)
			s.tell = false
		}
	}
	for idle := 0; idle < len(m.order) && room() > streamHead; {
		s := m.streams[m.order[m.turn%len(m.order)]]
		m.turn++
		c, ok := m.cut(s, room()-streamHead)
		if !ok {
			idle++
			continue
		}
		idle = 0
		p.chunks = append(p.chunks, c)
		r.chunks = append(r.chunks, c)
	}
}

// cut takes from a stream its next chunk of at most size bytes.
func (m *machine) cut(s *stream, size int) (chunk, bool) {
	if len(s.again) > 0 {
		c := s.again[0]
		if len(c.data) > size {
			return chunk{}, false
		}
		s.again = s.again[1:]
		m.resent++
		resent.Inc()
		return c, true
	}
	// No further than the stream's limit, or the connection's.
	// The limits are the peer's to choose, and may be too large for an int.
	n := int(min(uint64(min(len(s.pending), size, maxData)), s.limit-s.offset, m.peerMax-m.used))
	last := s.closed && !s.finSent && n == len(s.pending)
	if n == 0 && !last {
		return chunk{}, false
	}
	c := chunk{stream: s.id, offset: s.offset, data: slices.Clone(s.pending[:n]), fin: last}
	s.pending = s.pending[n:]
	s.offset += uint64(n)
	m.used += uint64(n)
	s.finSent = s.finSent || last
	s.unacked++
	return c, true
}

// ANCHOR_END: fill

// waiting reports whether there is anything that wants a place in a packet.
func (m *machine) waiting() bool {
	if m.tellMax || m.probe {
		return true
	}
	for _, s := range m.streams {
		if s.tell || len(s.again) > 0 || s.closed && !s.finSent && len(s.pending) == 0 ||
			len(s.pending) > 0 && s.offset < s.limit && m.used < m.peerMax {
			return true
		}
	}
	return false
}

// send returns the packets to send now.
func (m *machine) send(now time.Duration) []packet {
	if m.closing {
		m.closing = false
		m.number++
		return []packet{{id: m.id, number: m.number - 1, close: true}}
	}
	if m.err != nil {
		return nil
	}
	m.expire(now)
	m.paceAt = never
	var out []packet
	for m.err == nil {
		p := packet{id: m.id, number: m.number}
		if m.ackDue {
			p.acked = slices.Clone(m.received)
		}
		r := &record{number: m.number, at: now, delivered: m.delivered, deliveredAt: m.deliveredAt}
		if len(m.sent) == 0 {
			r.deliveredAt = now
		}
		open := m.waiting() && (m.probe || len(m.sent) < min(m.control.Window(), maxSent))
		if pace := m.control.Pace(); open && !m.probe && pace > 0 && len(m.sent) > 0 {
			if due := m.lastSent + time.Duration(float64(time.Second)/pace); now < due {
				open, m.paceAt = false, due
			}
		}
		if open {
			// Until the peer has answered, it may not know of the connection.
			p.hello = m.opener && !m.established
			m.fill(&p, r)
			p.ping = m.probe && len(p.chunks) == 0
			m.probe = false
			r.idle = !m.waiting()
		}
		if !p.eliciting() && len(p.acked) == 0 {
			return out
		}
		m.ackDue = false
		m.number++
		if p.eliciting() {
			m.sent = append(m.sent, r)
			m.lastSent = now
		}
		out = append(out, p)
		if !open {
			return out
		}
	}
	return out
}
