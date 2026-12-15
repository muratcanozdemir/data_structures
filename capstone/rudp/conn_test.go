package rudp

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"os"
	"sync"
	"testing"
	"time"
)

// lossy is a socket that loses, repeats and delays some of what it sends.
type lossy struct {
	net.PacketConn
	mu  sync.Mutex
	rng *rand.Rand
}

func (l *lossy) WriteTo(b []byte, to net.Addr) (int, error) {
	l.mu.Lock()
	fate := l.rng.IntN(100)
	l.mu.Unlock()
	switch {
	case fate < 5: // lost
	case fate < 10: // late
		c := bytes.Clone(b)
		time.AfterFunc(5*time.Millisecond, func() { l.PacketConn.WriteTo(c, to) })
	case fate < 12:
		l.PacketConn.WriteTo(b, to)
		fallthrough
	default:
		l.PacketConn.WriteTo(b, to)
	}
	return len(b), nil
}

func socket(t *testing.T, seed uint64) net.PacketConn {
	t.Helper()
	s, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	return &lossy{PacketConn: s, rng: rand.New(rand.NewPCG(seed, 1))}
}

// pair is both ends of a connection over sockets that misbehave.
func pair(t *testing.T, options Options) (dialled, accepted net.Conn, l *Listener) {
	t.Helper()
	l = ListenOn(socket(t, 1), options)
	t.Cleanup(func() { l.Close() })
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	c, err := DialOn(ctx, socket(t, 2), l.Addr(), options)
	if err != nil {
		t.Fatal(err)
	}
	s, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close(); s.Close() })
	return c, s, l
}

// Both directions at once, and then an end of stream each way.
func TestStreamsOverALossySocket(t *testing.T) {
	for name, control := range controllers {
		t.Run(name, func(t *testing.T) {
			c, s, _ := pair(t, Options{Control: control})
			data := payload(1 << 20)
			var group sync.WaitGroup
			group.Go(func() { // echo
				defer s.Close()
				if _, err := io.Copy(s, s); err != nil {
					t.Error(err)
				}
			})
			group.Go(func() {
				if _, err := c.Write(data); err != nil {
					t.Error(err)
				}
			})
			got := make([]byte, len(data))
			c.SetDeadline(time.Now().Add(time.Minute))
			if _, err := io.ReadFull(c, got); err != nil || !bytes.Equal(got, data) {
				t.Fatal("echo differs: ", err)
			}
			// Close tells the other end, which ends its copy and closes.
			c.Close()
			if _, err := c.Read(got); !errors.Is(err, net.ErrClosed) {
				t.Error("read after close: ", err)
			}
			group.Wait()
		})
	}
}

func TestDeadlines(t *testing.T) {
	c, _, _ := pair(t, Options{})
	c.SetReadDeadline(time.Now().Add(20 * time.Millisecond))
	if _, err := c.Read(make([]byte, 1)); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatal(err)
	}
	// A deadline set while a read waits interrupts it.
	c.SetReadDeadline(time.Time{})
	time.AfterFunc(20*time.Millisecond, func() { c.SetReadDeadline(time.Unix(1, 0)) })
	if _, err := c.Read(make([]byte, 1)); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatal(err)
	}
	// Nobody reads the other end, so a long write cannot finish.
	c.SetWriteDeadline(time.Now().Add(200 * time.Millisecond))
	n, err := c.Write(make([]byte, 4*bufferSegments*Payload))
	if !errors.Is(err, os.ErrDeadlineExceeded) || n == 0 {
		t.Fatal(n, err)
	}
}

func TestClosedListener(t *testing.T) {
	c, s, l := pair(t, Options{})
	l.Close()
	if _, err := l.Accept(); !errors.Is(err, net.ErrClosed) {
		t.Error(err)
	}
	// What was accepted carries on.
	go s.Write([]byte("still here"))
	got := make([]byte, 10)
	c.SetDeadline(time.Now().Add(30 * time.Second))
	if _, err := io.ReadFull(c, got); err != nil || string(got) != "still here" {
		t.Fatal(string(got), err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	if _, err := Dial(ctx, l.Addr().String(), Options{}); !errors.Is(err, context.DeadlineExceeded) {
		t.Error("connected to a closed listener: ", err)
	}
}

// A peer that no longer knows the connection says so.
func TestReset(t *testing.T) {
	c, s, _ := pair(t, Options{})
	s.(*Conn).abandon()
	c.SetDeadline(time.Now().Add(30 * time.Second))
	var err error
	for err == nil {
		_, err = c.Write([]byte("hello"))
		time.Sleep(10 * time.Millisecond)
	}
	if !errors.Is(err, errReset) {
		t.Error(err)
	}
}

func TestHTTP(t *testing.T) {
	l := ListenOn(socket(t, 3), Options{})
	server := &http.Server{ReadHeaderTimeout: 10 * time.Second, Handler: http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			// All first: HTTP/1 does not read and answer at once.
			body, _ := io.ReadAll(r.Body)
			w.Write(body)
		})}
	go server.Serve(l)
	defer server.Close()
	client := &http.Client{Timeout: time.Minute, Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, address string) (net.Conn, error) {
			return Dial(ctx, address, Options{})
		}}}
	defer client.CloseIdleConnections()
	data := payload(200_000)
	for range 3 { // on one connection
		response, err := client.Post("http://"+l.Addr().String(), "", bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		got, err := io.ReadAll(response.Body)
		response.Body.Close()
		if err != nil || !bytes.Equal(got, data) {
			t.Fatal(len(got), err)
		}
	}
}

// The timers run on a real connection too: one whose peer has gone silent
// keeps asking.
func TestAsksAfterASilentPeer(t *testing.T) {
	a, _, _ := pair(t, Options{KeepAlive: 20 * time.Millisecond})
	c := a.(*Conn)
	pings := func() int {
		c.mu.Lock()
		defer c.mu.Unlock()
		return c.m.pings
	}
	// The peer answers, so the count goes on returning to nothing.
	time.Sleep(200 * time.Millisecond)
	if _, err := a.Write(nil); err != nil || pings() > 3 {
		t.Fatal(err, pings())
	}
	c.locked(func() { c.transmit = func([]byte) {} }) // from now nothing leaves
	for deadline := time.Now().Add(10 * time.Second); pings() < 2; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("no pings")
		}
	}
}
