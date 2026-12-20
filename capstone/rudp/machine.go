package rudp

import (
	"errors"
	"slices"
	"time"
)

const (
	bufferSegments = 1024 // held for sending, and for reading: the largest window
	reorder        = 3    // later transmissions acknowledged before one is lost
	minTimeout     = 200 * time.Millisecond
	maxTimeout     = 10 * time.Second
	firstTimeout   = time.Second
	attempts       = 10 // timeouts in a row before the peer is taken to be gone
	keepAlive      = 15 * time.Second
	paceSlack      = 2 * time.Millisecond
	never          = time.Duration(1<<63 - 1)
)

var (
	errReset = errors.New("rudp: connection reset by peer")
	errGone  = errors.New("rudp: peer stopped answering")
)

// segment is one piece of the outgoing stream, kept until acknowledged.
type segment struct {
	data []byte
	fin  bool

	sent         bool
	acked, lost  bool
	transmission uint64 // of the latest sending
	sentAt       time.Duration
	delivered    uint64 // count when sent, to measure the delivery rate
	deliveredAt  time.Duration
	idle         bool // sent when there was nothing more to send
}

// machine is one end of a connection, as a pure state machine: it has no
// goroutine, clock or socket. Packets and the time are handed to it, and it
// says what to send and when it next wants to be asked.
type machine struct {
	id      uint32
	control Controller

	established, opener bool
	answer              bool // a SYN is to be answered, or sent
	err                 error

	// Sending.
	queue        []*segment // queue[0] is segment number base
	base         uint64
	next         uint64 // the first segment never sent
	transmission uint64
	highest      uint64 // latest transmission acknowledged
	recovery     uint64 // losses before this transmission are already answered
	peerWindow   uint64
	delivered    uint64
	deliveredAt  time.Duration
	srtt, rttvar time.Duration
	timeout      time.Duration
	retryAt      time.Duration // when to give up waiting
	timeouts     int
	paceAt       time.Duration
	probe        bool // send one segment although the peer has no room
	closed       bool // a FIN has been queued

	// Asking after a peer that has said nothing.
	keepAlive time.Duration // silence before asking; not positive: never ask
	pingAt    time.Duration
	pings     int // unanswered

	// Receiving.
	expected  uint64 // the first segment not yet received
	early     map[uint64]packet
	readable  [][]byte
	finished  bool // the peer's FIN has been reached
	ackDue    bool
	echo      uint64
	latest    uint64 // the last segment to arrive, reported first
	announced int    // the window last sent

	retransmitted uint64
}

func newMachine(id uint32, control Controller, opener bool) *machine {
	m := &machine{id: id, control: control, opener: opener, answer: opener,
		early: map[uint64]packet{}, timeout: firstTimeout, retryAt: never, keepAlive: keepAlive,
		peerWindow: initialWindow, echo: noSequence, announced: bufferSegments}
	return m
}

// window is how many segments from expected on there is room for. What is held
// beyond a gap lies inside it, so it never takes back what it has offered.
func (m *machine) window() int { return bufferSegments - len(m.readable) }

// write takes as much of b as there is room for.
func (m *machine) write(b []byte) (n int) {
	for len(b) > 0 && !m.closed && m.err == nil {
		// Fill the last segment if it has not left yet.
		if i := len(m.queue) - 1; i >= 0 && !m.queue[i].sent && len(m.queue[i].data) < Payload {
			room := min(Payload-len(m.queue[i].data), len(b))
			m.queue[i].data = append(m.queue[i].data, b[:room]...)
			b, n = b[room:], n+room
			continue
		}
		if len(m.queue) >= bufferSegments {
			break
		}
		size := min(Payload, len(b))
		m.queue = append(m.queue, &segment{data: append(make([]byte, 0, Payload), b[:size]...)})
		b, n = b[size:], n+size
	}
	return n
}

// close ends the outgoing stream. What was written is still delivered.
func (m *machine) close() {
	if !m.closed {
		m.closed = true
		m.queue = append(m.queue, &segment{fin: true})
	}
}

// read copies out received data. eof means that there will be no more.
func (m *machine) read(b []byte) (n int, eof bool) {
	for len(b) > 0 && len(m.readable) > 0 {
		c := copy(b, m.readable[0])
		b, n = b[c:], n+c
		if m.readable[0] = m.readable[0][c:]; len(m.readable[0]) == 0 {
			m.readable = m.readable[1:]
		}
	}
	// Say so when a window that had all but closed opens again.
	if m.announced < bufferSegments/4 && m.window() >= bufferSegments/2 {
		m.ackDue = true
	}
	return n, n == 0 && m.finished && len(m.readable) == 0
}

// done reports whether both streams have ended and arrived.
func (m *machine) done() bool { return m.closed && len(m.queue) == 0 && m.finished }

func (m *machine) fail(err error) {
	if m.err == nil {
		m.err = err
	}
}

func (m *machine) receive(now time.Duration, p packet) {
	if p.id != m.id || m.err != nil {
		return
	}
	if p.flags&flagRST != 0 {
		m.fail(errReset)
		return
	}
	if p.flags&flagSYN != 0 {
		if m.opener == (p.flags&flagACK == 0) {
			return // our own kind of SYN
		}
		if !m.opener {
			m.answer = true // again, if the first answer was lost
		}
	}
	m.pings, m.pingAt = 0, now+m.keepAlive // it is there
	if !m.established {
		if m.opener && p.flags&(flagSYN|flagACK) != flagSYN|flagACK {
			return
		}
		m.established, m.answer = true, !m.opener
		m.timeouts, m.timeout, m.retryAt = 0, firstTimeout, never
		if m.opener {
			m.ackDue = true
		}
	}
	if p.flags&flagSYN != 0 {
		m.peerWindow = uint64(p.window)
		if m.opener && p.flags&flagACK != 0 {
			m.ackDue = true
		}
		return
	}
	if p.flags&flagACK != 0 {
		m.acknowledged(now, p)
	}
	if len(p.data) > 0 || p.flags&flagFIN != 0 {
		m.arrived(p)
	}
	if p.flags&flagPING != 0 {
		m.ackDue = true
	}
}

// ANCHOR: ping

// idle reports whether nothing is awaited from the peer, so that only a ping
// would show that it had gone.
func (m *machine) idle() bool { return m.established && m.keepAlive > 0 && m.retryAt == never }

// ping asks a silent peer for an answer, waiting longer after each try, and
// gives it up when enough have gone unanswered.
func (m *machine) ping(now time.Duration) (out []packet) {
	if !m.idle() || now < m.pingAt {
		return nil
	}
	if m.pings == attempts {
		m.fail(errGone)
		return nil
	}
	m.pingAt = now + min(m.timeout<<m.pings, maxTimeout)
	m.pings++
	return []packet{m.stamp(packet{flags: flagPING})}
}

// ANCHOR_END: ping

// arrived takes in a segment of the peer's stream.
func (m *machine) arrived(p packet) {
	m.ackDue, m.echo, m.latest = true, p.transmission, p.seq
	if p.seq < m.expected || p.seq >= m.expected+uint64(m.window()) {
		return // a copy of an old one, or one there is no room for
	}
	m.early[p.seq] = p
	for {
		q, ok := m.early[m.expected]
		if !ok {
			return
		}
		delete(m.early, m.expected)
		m.expected++
		if len(q.data) > 0 && !m.finished {
			m.readable = append(m.readable, q.data)
		}
		m.finished = m.finished || q.flags&flagFIN != 0
	}
}

// ANCHOR: ack

// acknowledged takes in what the peer says it has.
func (m *machine) acknowledged(now time.Duration, p packet) {
	if p.ack > m.next || p.ack < m.base {
		if p.ack > m.next {
			return // it cannot have what was never sent
		}
	} else {
		if m.peerWindow == 0 && p.window > 0 {
			// What was sent to ask whether there was room found none.
			for n := m.base; n < m.next; n++ {
				m.queue[n-m.base].lost = !m.queue[n-m.base].acked
			}
		}
		if m.peerWindow = uint64(p.window); m.peerWindow == 0 {
			m.timeouts = 0 // it has no room, but it is there
		}
	}
	var echoed *segment
	acked := 0
	take := func(s *segment) {
		if s.sent && s.transmission == p.echo {
			echoed = s
		}
		if !s.acked {
			s.acked, s.lost = true, false
			acked++
			m.highest = max(m.highest, s.transmission)
		}
	}
	for n := m.base; n < p.ack && n < m.next; n++ {
		take(m.queue[n-m.base])
	}
	for _, have := range p.have {
		for n := max(have.first, m.base); n < min(have.end, m.next); n++ {
			take(m.queue[n-m.base])
		}
	}
	for len(m.queue) > 0 && m.queue[0].acked {
		m.queue, m.base = m.queue[1:], m.base+1
	}
	if acked == 0 {
		return
	}
	m.delivered += uint64(acked)
	m.deliveredAt = now
	m.timeouts = 0
	sample := Sample{Now: now, Acked: acked, Delivered: m.delivered}
	if echoed != nil {
		sample.RTT, sample.Sent, sample.Idle = now-echoed.sentAt, echoed.delivered, echoed.idle
		if over := now - echoed.deliveredAt; over > 0 {
			sample.Rate = float64(m.delivered-echoed.delivered) / over.Seconds()
		}
		m.measure(sample.RTT)
	}
	lost := m.detect()
	sample.InFlight = m.inFlight()
	m.control.Ack(sample)
	if lost {
		m.control.Loss(sample.InFlight)
	}
	if sample.InFlight > 0 {
		m.retryAt = now + m.timeout
	} else {
		m.retryAt = never
	}
}

// detect marks as lost what was sent well before something that has arrived,
// and reports whether this is news: a loss in a window not yet answered for.
func (m *machine) detect() (news bool) {
	for n := m.base; n < m.next; n++ {
		s := m.queue[n-m.base]
		if !s.acked && !s.lost && s.transmission+reorder <= m.highest {
			s.lost = true
			if s.transmission >= m.recovery {
				news = true
			}
		}
	}
	if news {
		m.recovery = m.transmission
	}
	return news
}

// ANCHOR_END: ack

// measure updates the estimate of the round trip, and how long to wait for an
// answer, as RFC 6298 says.
func (m *machine) measure(rtt time.Duration) {
	if m.srtt == 0 {
		m.srtt, m.rttvar = rtt, rtt/2
	} else {
		m.rttvar = (3*m.rttvar + (m.srtt - rtt).Abs()) / 4
		m.srtt = (7*m.srtt + rtt) / 8
	}
	m.timeout = min(max(m.srtt+4*m.rttvar, minTimeout), maxTimeout)
}

func (m *machine) inFlight() (n int) {
	for seq := m.base; seq < m.next; seq++ {
		if s := m.queue[seq-m.base]; !s.acked && !s.lost {
			n++
		}
	}
	return n
}

// expire acts on a timer that has run out.
func (m *machine) expire(now time.Duration) {
	if now < m.retryAt {
		return
	}
	m.retryAt = never
	if m.timeouts++; m.timeouts > attempts {
		m.fail(errGone)
		return
	}
	m.timeout = min(2*m.timeout, maxTimeout)
	if !m.established {
		m.answer = true
		return
	}
	if m.peerWindow == 0 && len(m.queue) > 0 {
		// No room, which is no sign of congestion. Send the first segment
		// again: the answer will say whether that has changed.
		m.probe = true
		m.queue[0].lost = m.queue[0].sent
		return
	}
	for seq := m.base; seq < m.next; seq++ {
		if s := m.queue[seq-m.base]; !s.acked {
			s.lost = true
		}
	}
	m.recovery = m.transmission
	m.control.Timeout()
}

// ranges lists what has arrived beyond the first gap, the newest first.
func (m *machine) ranges() []span {
	if len(m.early) == 0 {
		return nil
	}
	held := make([]uint64, 0, len(m.early))
	for n := range m.early {
		held = append(held, n)
	}
	slices.Sort(held)
	var all []span
	for _, n := range held {
		if i := len(all) - 1; i >= 0 && all[i].end == n {
			all[i].end++
		} else {
			all = append(all, span{n, n + 1})
		}
	}
	// The one that just grew is news; the rest have been told before.
	if i := slices.IndexFunc(all, func(s span) bool { return s.first <= m.latest && m.latest < s.end }); i > 0 {
		all[0], all[i] = all[i], all[0]
	}
	return all[:min(len(all), maxRanges)]
}

func (m *machine) stamp(p packet) packet {
	p.id = m.id
	p.window = uint32(m.window())
	if m.established {
		p.flags |= flagACK
		p.ack, p.echo, p.have = m.expected, m.echo, m.ranges()
		m.ackDue, m.announced = false, int(p.window)
	}
	return p
}

// ANCHOR: send

// send returns everything that may be sent now.
func (m *machine) send(now time.Duration) (out []packet) {
	if m.err != nil {
		return nil
	}
	m.expire(now)
	if m.err != nil {
		return nil
	}
	if m.answer {
		flags := byte(flagSYN)
		if !m.opener {
			flags |= flagACK
		}
		out = append(out, packet{flags: flags, id: m.id, window: uint32(m.window())})
		m.answer = false
		if m.opener {
			m.retryAt = now + m.timeout
		}
	}
	if !m.established {
		return out
	}

	// Lost segments first, then new ones, as far as the three limits allow:
	// the peer's room, the congestion window and the pace.
	flight := m.inFlight()
	if m.paceAt < now-paceSlack {
		m.paceAt = now - paceSlack // no saving up for a burst
	}
	for seq := m.base; seq < m.base+uint64(len(m.queue)); seq++ {
		s := m.queue[seq-m.base]
		if s.acked || (s.sent && !s.lost) {
			continue
		}
		room := seq < m.base+m.peerWindow || (m.probe && seq == m.base)
		if !room || flight >= max(1, m.control.Window()) || m.paceAt > now {
			break
		}
		if pace := m.control.Pace(); pace > 0 {
			m.paceAt += time.Duration(float64(time.Second) / pace)
		}
		if s.sent {
			m.retransmitted++
			retransmits.Inc()
		}
		m.probe = false
		if flight == 0 {
			m.deliveredAt = now // after a pause, the rate is measured from here
		}
		s.sent, s.lost, s.transmission = true, false, m.transmission
		s.sentAt, s.delivered, s.deliveredAt = now, m.delivered, m.deliveredAt
		s.idle = seq == m.base+uint64(len(m.queue))-1 && len(s.data) < Payload
		m.transmission++
		m.next = max(m.next, seq+1)
		flight++
		p := packet{seq: seq, transmission: s.transmission, data: s.data}
		if s.fin {
			p.flags |= flagFIN
		}
		out = append(out, m.stamp(p))
		if m.retryAt == never {
			m.retryAt = now + m.timeout
		}
	}
	// With data waiting and no room at all, a lost window update would leave
	// both ends waiting. Ask again in a while.
	if flight == 0 && len(m.queue) > 0 && m.peerWindow == 0 && m.retryAt == never {
		m.retryAt = now + m.timeout
	}
	out = append(out, m.ping(now)...)
	if m.ackDue {
		out = append(out, m.stamp(packet{}))
	}
	return out
}

// ANCHOR_END: send

// wake is when send is next worth calling, if nothing arrives first.
func (m *machine) wake() time.Duration {
	if m.err != nil {
		return never
	}
	at := m.retryAt
	if m.idle() {
		at = m.pingAt
	}
	// Is only the pace holding something back?
	if m.established && m.inFlight() < max(1, m.control.Window()) {
		for seq := m.base; seq < m.base+uint64(len(m.queue)); seq++ {
			if s := m.queue[seq-m.base]; !s.acked && (!s.sent || s.lost) {
				if seq < m.base+m.peerWindow || (m.probe && seq == m.base) {
					at = min(at, m.paceAt)
				}
				break
			}
		}
	}
	return at
}
