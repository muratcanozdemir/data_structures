// Package rudp is a reliable byte stream over UDP: what TCP does, built on
// datagrams that may be lost, repeated or reordered. It retransmits what is
// lost, never sends more than the receiver has room for, and holds back
// according to a choice of congestion control, Reno or BBR. Its connections
// are net.Conn and its listener a net.Listener, so an HTTP server runs over it
// unchanged.
//
// There is no authentication or encryption: run it only on a trusted network.
package rudp

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"io"
	"net"
	"os"
	"sync"
	"time"
)

const (
	backlog     = 128              // connections not yet accepted
	finalWait   = 10 * time.Second // for the peer's end, after Close
	socketSpace = 4 << 20
)

// Options tune a connection. Zero values select the defaults.
type Options struct {
	Control func() Controller // BBR if nil
	// KeepAlive is how long the peer may say nothing before it is asked
	// whether it is there. Zero selects 15 seconds; negative never asks.
	KeepAlive time.Duration
}

func (o Options) machine(id uint32, opener bool) *machine {
	m := newMachine(id, o.control(), opener)
	if o.KeepAlive != 0 {
		m.keepAlive = o.KeepAlive
	}
	return m
}

func (o Options) control() Controller {
	if o.Control == nil {
		return BBR()
	}
	return o.Control()
}

// Conn is one connection. Its methods may be called concurrently.
type Conn struct {
	transmit      func([]byte)
	release       func() // takes it off its socket
	local, remote net.Addr
	start         time.Time

	mu       sync.Mutex
	changed  *sync.Cond
	m        *machine
	timer    *time.Timer
	closed   bool // by Close
	released bool
	leaving  *time.Timer // releases it
	read     deadline
	write    deadline
}

var _ net.Conn = (*Conn)(nil)

type deadline struct {
	at    time.Time
	alarm *time.Timer
}

func (d *deadline) passed() bool { return !d.at.IsZero() && !time.Now().Before(d.at) }

func newConn(m *machine, local, remote net.Addr, transmit func([]byte), release func()) *Conn {
	c := &Conn{m: m, local: local, remote: remote, transmit: transmit, release: release, start: time.Now()}
	c.changed = sync.NewCond(&c.mu)
	c.timer = time.AfterFunc(time.Hour, func() { c.locked(func() {}) })
	c.timer.Stop()
	return c
}

func (c *Conn) now() time.Duration { return time.Since(c.start) }

// locked changes the connection and then does what follows from the change.
func (c *Conn) locked(change func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	change()
	c.flush()
}

// flush sends what is now due, sets the timer and wakes anyone waiting. The
// caller holds mu.
func (c *Conn) flush() {
	if c.released {
		return
	}
	if c.closed {
		// Nobody will read any more. Taking the data keeps the peer's end of
		// stream from being stuck behind a full buffer.
		c.m.readable = nil
	}
	for _, p := range c.m.send(c.now()) {
		c.transmit(p.encode())
	}
	c.changed.Broadcast()
	if at := c.m.wake(); at != never {
		c.timer.Reset(max(0, at-c.now()))
	} else {
		c.timer.Stop()
	}
	switch {
	case c.m.err != nil:
		c.drop()
	case c.m.done() && c.leaving == nil:
		// Stay a while, to acknowledge the peer's end again if it asks.
		c.leaving = time.AfterFunc(2*c.m.timeout, c.abandon)
	case c.closed && len(c.m.queue) == 0 && !c.m.finished && c.leaving == nil:
		c.leaving = time.AfterFunc(finalWait, c.abandon)
	}
}

func (c *Conn) abandon() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.drop()
}

func (c *Conn) drop() {
	if !c.released {
		c.released = true
		c.timer.Stop()
		c.release()
	}
}

func (c *Conn) receive(p packet) {
	c.locked(func() { c.m.receive(c.now(), p) })
}

// Read implements net.Conn.
func (c *Conn) Read(b []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for {
		switch {
		case c.closed:
			return 0, net.ErrClosed
		case c.read.passed():
			return 0, os.ErrDeadlineExceeded
		case len(b) == 0:
			return 0, nil
		}
		n, eof := c.m.read(b)
		switch {
		case n > 0:
			c.flush() // there is room again
			return n, nil
		case eof:
			return 0, io.EOF
		case c.m.err != nil:
			return 0, c.m.err
		}
		c.changed.Wait()
	}
}

// Write implements net.Conn. It returns once all of b is queued to be sent.
func (c *Conn) Write(b []byte) (written int, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for {
		switch {
		case c.closed:
			return written, net.ErrClosed
		case c.write.passed():
			return written, os.ErrDeadlineExceeded
		case c.m.err != nil:
			return written, c.m.err
		}
		if n := c.m.write(b[written:]); n > 0 {
			written += n
			c.flush()
		}
		if written == len(b) {
			return written, nil
		}
		c.changed.Wait()
	}
}

// Close ends the connection. It does not wait: what was written goes on being
// sent until it arrives or the peer is given up.
func (c *Conn) Close() error {
	c.locked(func() {
		if !c.closed {
			c.closed = true
			c.m.close()
		}
	})
	return nil
}

// LocalAddr implements net.Conn.
func (c *Conn) LocalAddr() net.Addr { return c.local }

// RemoteAddr implements net.Conn.
func (c *Conn) RemoteAddr() net.Addr { return c.remote }

// Retransmitted is how many segments have been sent again.
func (c *Conn) Retransmitted() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.m.retransmitted
}

func (c *Conn) set(d *deadline, at time.Time) {
	d.at = at
	if d.alarm != nil {
		d.alarm.Stop()
	}
	if !at.IsZero() {
		d.alarm = time.AfterFunc(time.Until(at), func() {
			c.mu.Lock()
			defer c.mu.Unlock()
			c.changed.Broadcast()
		})
	}
	c.changed.Broadcast()
}

// SetDeadline implements net.Conn.
func (c *Conn) SetDeadline(at time.Time) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.set(&c.read, at)
	c.set(&c.write, at)
	return nil
}

// SetReadDeadline implements net.Conn.
func (c *Conn) SetReadDeadline(at time.Time) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.set(&c.read, at)
	return nil
}

// SetWriteDeadline implements net.Conn.
func (c *Conn) SetWriteDeadline(at time.Time) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.set(&c.write, at)
	return nil
}

// receiveFrom hands each packet of a socket on, until the socket is closed.
func receiveFrom(socket net.PacketConn, deliver func(packet, net.Addr)) {
	buffer := make([]byte, maxPacket+1) // one more shows a packet too long
	for {
		n, from, err := socket.ReadFrom(buffer)
		if err != nil {
			if t, ok := err.(net.Error); ok && t.Timeout() {
				continue
			}
			return
		}
		if p, err := decode(buffer[:n]); err == nil {
			deliver(p, from)
		}
	}
}

func enlarge(socket net.PacketConn) {
	// A sender outruns a reader for a moment; the default buffer is small.
	if udp, ok := socket.(*net.UDPConn); ok {
		udp.SetReadBuffer(socketSpace)
		udp.SetWriteBuffer(socketSpace)
	}
}

// Dial connects to a listener.
func Dial(ctx context.Context, address string, options Options) (*Conn, error) {
	remote, err := net.ResolveUDPAddr("udp", address)
	if err != nil {
		return nil, err
	}
	socket, err := net.ListenUDP("udp", nil)
	if err != nil {
		return nil, err
	}
	return DialOn(ctx, socket, remote, options)
}

// DialOn connects over a socket, which the connection then owns and closes.
func DialOn(ctx context.Context, socket net.PacketConn, remote net.Addr, options Options) (_ *Conn, err error) {
	ctx, end := dials.Within(ctx)
	defer end(&err)
	enlarge(socket)
	var id [4]byte
	rand.Read(id[:])
	c := newConn(options.machine(binary.BigEndian.Uint32(id[:]), true), socket.LocalAddr(), remote,
		func(b []byte) { socket.WriteTo(b, remote) }, // a failure is one more loss
		func() { socket.Close() })
	go receiveFrom(socket, func(p packet, from net.Addr) {
		if from.String() == remote.String() {
			c.receive(p)
		}
	})
	stop := context.AfterFunc(ctx, func() { c.locked(func() { c.m.fail(context.Cause(ctx)) }) })
	defer stop()
	c.mu.Lock()
	defer c.mu.Unlock()
	c.flush()
	for !c.m.established && c.m.err == nil {
		c.changed.Wait()
	}
	if c.m.err != nil {
		return nil, c.m.err
	}
	return c, nil
}

type connID struct {
	from string
	id   uint32
}

// Listener accepts connections on one socket.
type Listener struct {
	socket  net.PacketConn
	options Options
	waiting chan *Conn
	done    chan struct{}

	mu     sync.Mutex
	conns  map[connID]*Conn
	closed bool
}

var _ net.Listener = (*Listener)(nil)

// Listen opens a UDP socket and accepts connections on it.
func Listen(address string, options Options) (*Listener, error) {
	at, err := net.ResolveUDPAddr("udp", address)
	if err != nil {
		return nil, err
	}
	socket, err := net.ListenUDP("udp", at)
	if err != nil {
		return nil, err
	}
	return ListenOn(socket, options), nil
}

// ListenOn accepts connections on a socket, which the listener then owns.
func ListenOn(socket net.PacketConn, options Options) *Listener {
	enlarge(socket)
	l := &Listener{socket: socket, options: options, waiting: make(chan *Conn, backlog),
		done: make(chan struct{}), conns: map[connID]*Conn{}}
	go receiveFrom(socket, l.deliver)
	return l
}

func (l *Listener) deliver(p packet, from net.Addr) {
	key := connID{from.String(), p.id}
	l.mu.Lock()
	c := l.conns[key]
	if c == nil && !l.closed && p.flags&(flagSYN|flagACK|flagRST) == flagSYN && len(l.waiting) < backlog {
		c = newConn(l.options.machine(p.id, false), l.socket.LocalAddr(), from,
			func(b []byte) { l.socket.WriteTo(b, from) },
			func() { l.forget(key) })
		l.conns[key] = c
		l.waiting <- c
	}
	l.mu.Unlock()
	switch {
	case c != nil:
		c.receive(p)
	case p.flags&(flagSYN|flagRST) == 0:
		// Tell a peer that believes in a connection that there is none.
		l.socket.WriteTo(packet{flags: flagRST, id: p.id}.encode(), from)
	}
}

func (l *Listener) forget(key connID) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.conns, key)
	if l.closed && len(l.conns) == 0 {
		l.socket.Close()
	}
}

// Accept implements net.Listener.
func (l *Listener) Accept() (net.Conn, error) {
	select {
	case <-l.done:
		return nil, net.ErrClosed
	default:
	}
	select {
	case c := <-l.waiting:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}

// Close stops accepting. Connections already accepted carry on, and the socket
// closes with the last of them.
func (l *Listener) Close() error {
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return nil
	}
	l.closed = true
	close(l.done)
	var refused []*Conn
	for len(l.waiting) > 0 {
		refused = append(refused, <-l.waiting)
	}
	if len(l.conns) == 0 {
		l.socket.Close()
	}
	l.mu.Unlock()
	for _, c := range refused {
		c.mu.Lock()
		c.transmit(packet{flags: flagRST, id: c.m.id}.encode())
		c.m.fail(errReset)
		c.drop()
		c.mu.Unlock()
	}
	return nil
}

// Addr implements net.Listener.
func (l *Listener) Addr() net.Addr { return l.socket.LocalAddr() }
