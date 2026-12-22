package quicmux

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"sync"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/rudp"
)

// Options configure connections. A nil Control means rudp.BBR.
type Options struct {
	Control func() rudp.Controller
}

func (o Options) control() rudp.Controller {
	if o.Control == nil {
		return rudp.BBR()
	}
	return o.Control()
}

// Conn is one connection. Its methods, and its streams', may be called
// concurrently.
type Conn struct {
	mu      sync.Mutex
	changed *sync.Cond // on anything a waiting call could be waiting for
	machine *machine
	start   time.Time
	timer   *time.Timer
	write   func([]byte)
	release func() // of the socket or the listener's entry, once
}

func newConn(m *machine, write func([]byte), release func()) *Conn {
	c := &Conn{machine: m, start: time.Now(), write: write, release: release}
	c.changed = sync.NewCond(&c.mu)
	c.timer = time.AfterFunc(time.Hour, func() { c.do(func() {}) })
	return c
}

// do changes the machine under the lock, then sends what follows from it and
// sets the timer for what comes next.
func (c *Conn) do(change func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	change()
	c.flush()
}

func (c *Conn) flush() {
	now := time.Since(c.start)
	for _, p := range c.machine.send(now) {
		c.write(p.encode())
	}
	if c.machine.err == nil {
		c.timer.Reset(max(c.machine.wake()-time.Since(c.start), time.Millisecond))
	} else if c.release != nil {
		c.timer.Stop()
		c.release()
		c.release = nil
	}
	c.changed.Broadcast()
}

func (c *Conn) receive(p packet) {
	c.do(func() { c.machine.receive(time.Since(c.start), p) })
}

// wait sleeps until ready, the connection's end or ctx's. The lock is held.
func (c *Conn) wait(ctx context.Context, ready func() bool) error {
	stop := context.AfterFunc(ctx, func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		c.changed.Broadcast()
	})
	defer stop()
	for !ready() {
		if c.machine.err != nil {
			return c.machine.err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		c.changed.Wait()
	}
	return nil
}

// Stream is one of a connection's streams: bytes in order, in both directions.
type Stream struct {
	conn *Conn
	s    *stream
}

// OpenStream makes a new stream. It does not wait: the peer learns of the stream
// when something is written to it, or it is closed.
func (c *Conn) OpenStream() (*Stream, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	s, err := c.machine.open()
	if err != nil {
		return nil, err
	}
	return &Stream{c, s}, nil
}

// AcceptStream waits for the next stream the peer opens.
func (c *Conn) AcceptStream(ctx context.Context) (*Stream, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.wait(ctx, func() bool { return len(c.machine.accept) > 0 }); err != nil {
		return nil, err
	}
	s := c.machine.accept[0]
	c.machine.accept = c.machine.accept[1:]
	return &Stream{c, s}, nil
}

// Read implements io.Reader.
func (st *Stream) Read(b []byte) (int, error) {
	c := st.conn
	c.mu.Lock()
	defer c.mu.Unlock()
	err := c.wait(context.Background(), func() bool { return len(st.s.ready) > 0 || st.s.eof() || len(b) == 0 })
	if len(st.s.ready) == 0 {
		if st.s.eof() {
			return 0, io.EOF
		}
		return 0, err
	}
	n := c.machine.read(st.s, b)
	c.flush() // the peer may now send more
	return n, nil
}

// Write implements io.Writer. It returns once all of b is queued to be sent.
func (st *Stream) Write(b []byte) (written int, err error) {
	c := st.conn
	c.mu.Lock()
	defer c.mu.Unlock()
	for {
		if st.s.closed {
			return written, errors.New("quicmux: the stream is closed")
		}
		if c.machine.err != nil {
			return written, c.machine.err
		}
		n := st.s.write(b[written:])
		written += n
		c.flush()
		if written == len(b) {
			return written, nil
		}
		if err := c.wait(context.Background(), func() bool { return len(st.s.pending) < sendBuffer }); err != nil {
			return written, err
		}
	}
}

// Close ends what is written to the stream; reading may go on. It does not wait
// for what was written to arrive.
func (st *Stream) Close() error {
	st.conn.do(func() { st.s.closed = true })
	return nil
}

// Close ends the connection and all its streams at once. What has not yet
// arrived may be lost: to be sure of it, have the peer answer first.
func (c *Conn) Close() error {
	c.do(c.machine.close)
	return nil
}

// receiveFrom delivers the packets arriving at a socket until it is closed.
func receiveFrom(socket net.PacketConn, deliver func(packet, net.Addr)) {
	buffer := make([]byte, maxPacket+1)
	for {
		n, from, err := socket.ReadFrom(buffer)
		if errors.Is(err, net.ErrClosed) {
			return
		}
		if err != nil {
			continue // such as a port that refused an earlier packet
		}
		if p, err := decode(buffer[:n]); err == nil {
			deliver(p, from)
		}
	}
}

// Dial connects to a listener, and waits for it to answer.
func Dial(ctx context.Context, address string, options Options) (*Conn, error) {
	remote, err := net.ResolveUDPAddr("udp", address)
	if err != nil {
		return nil, err
	}
	socket, err := net.ListenPacket("udp", ":0")
	if err != nil {
		return nil, err
	}
	return dialOn(ctx, socket, remote, options)
}

// dialOn connects over a socket, which the connection then owns.
func dialOn(ctx context.Context, socket net.PacketConn, remote net.Addr, options Options) (*Conn, error) {
	var id [4]byte
	rand.Read(id[:]) // never fails
	m := newMachine(binary.BigEndian.Uint32(id[:]), options.control(), true)
	c := newConn(m, func(b []byte) { socket.WriteTo(b, remote) }, func() { socket.Close() })
	go receiveFrom(socket, func(p packet, from net.Addr) {
		if from.String() == remote.String() {
			c.receive(p)
		}
	})
	c.do(func() { m.probe = true }) // say hello
	c.mu.Lock()
	err := c.wait(ctx, func() bool { return m.established })
	c.mu.Unlock()
	if err != nil {
		c.Close()
		return nil, err
	}
	return c, nil
}

// maxConns is how many connections a listener holds.
const maxConns = 1000

type connID struct {
	from string
	id   uint32
}

// Listener accepts connections on a socket.
type Listener struct {
	socket  net.PacketConn
	options Options

	mu     sync.Mutex
	conns  map[connID]*Conn
	gone   map[connID]bool // lately closed, so that late packets open nothing
	past   []connID
	accept chan *Conn
	closed chan struct{}
	once   sync.Once
}

// Listen accepts connections on a UDP address.
func Listen(address string, options Options) (*Listener, error) {
	socket, err := net.ListenPacket("udp", address)
	if err != nil {
		return nil, err
	}
	return listenOn(socket, options), nil
}

func listenOn(socket net.PacketConn, options Options) *Listener {
	l := &Listener{socket: socket, options: options, conns: map[connID]*Conn{}, gone: map[connID]bool{},
		accept: make(chan *Conn, 64), closed: make(chan struct{})}
	go receiveFrom(socket, l.deliver)
	return l
}

// Addr is where the listener listens.
func (l *Listener) Addr() net.Addr { return l.socket.LocalAddr() }

func (l *Listener) deliver(p packet, from net.Addr) {
	key := connID{from.String(), p.id}
	l.mu.Lock()
	c := l.conns[key]
	// Only the reading goroutine adds connections and offers them, so room seen
	// in the channel is still there below.
	if c == nil && p.hello && !l.gone[key] && len(l.conns) < maxConns && len(l.accept) < cap(l.accept) {
		c = newConn(newMachine(p.id, l.options.control(), false),
			func(b []byte) { l.socket.WriteTo(b, from) }, func() { l.forget(key) })
		l.conns[key] = c
		l.accept <- c
	}
	l.mu.Unlock()
	if c != nil {
		c.receive(p)
	}
}

func (l *Listener) forget(key connID) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.conns, key)
	l.gone[key] = true
	if l.past = append(l.past, key); len(l.past) > maxConns {
		delete(l.gone, l.past[0])
		l.past = l.past[1:]
	}
}

// Accept waits for the next connection.
func (l *Listener) Accept(ctx context.Context) (*Conn, error) {
	select {
	case c := <-l.accept:
		return c, nil
	case <-l.closed:
		return nil, ErrClosed
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// Close closes every connection and the socket.
func (l *Listener) Close() error {
	var err error
	l.once.Do(func() {
		close(l.closed)
		l.mu.Lock()
		var open []*Conn
		for _, c := range l.conns {
			open = append(open, c)
		}
		l.mu.Unlock()
		for _, c := range open {
			c.Close()
		}
		err = l.socket.Close()
	})
	return err
}
