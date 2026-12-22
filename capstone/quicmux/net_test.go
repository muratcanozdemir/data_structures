package quicmux

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math/rand/v2"
	"net"
	"sync"
	"testing"
	"time"
)

// lossy is a socket that drops some of what it is given to send.
type lossy struct {
	net.PacketConn
	chance float64
}

func (l lossy) WriteTo(b []byte, to net.Addr) (int, error) {
	if rand.Float64() < l.chance {
		return len(b), nil
	}
	return l.PacketConn.WriteTo(b, to)
}

func socket(t *testing.T) net.PacketConn {
	t.Helper()
	s, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Skip("no UDP here:", err)
	}
	return s
}

// echo accepts connections and sends back what each stream brings.
func echo(l *Listener) {
	for {
		c, err := l.Accept(context.Background())
		if err != nil {
			return
		}
		go func() {
			for {
				s, err := c.AcceptStream(context.Background())
				if err != nil {
					return
				}
				go func() {
					io.Copy(s, s)
					s.Close()
				}()
			}
		}()
	}
}

// Many streams at once, each larger than the windows, through a socket that
// loses one packet in twenty.
func TestOverUDP(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	l := listenOn(lossy{socket(t), 0.05}, Options{})
	defer l.Close()
	go echo(l)
	c, err := dialOn(ctx, lossy{socket(t), 0.05}, l.Addr(), Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	var wait sync.WaitGroup
	for i := range 8 {
		wait.Go(func() {
			s, err := c.OpenStream()
			if err != nil {
				t.Error(err)
				return
			}
			want := message(i, 400_000*(i%3)) // some are empty
			go func() {
				if _, err := s.Write(want); err != nil {
					t.Error(err)
				}
				s.Close()
			}()
			got, err := io.ReadAll(s)
			if err != nil || !bytes.Equal(got, want) {
				t.Errorf("stream %d: %d bytes back of %d, %v", i, len(got), len(want), err)
			}
		})
	}
	wait.Wait()
}

func TestCloseAndCancel(t *testing.T) {
	ctx := context.Background()
	l, err := Listen("127.0.0.1:0", Options{})
	if err != nil {
		t.Skip("no UDP here:", err)
	}
	c, err := Dial(ctx, l.Addr().String(), Options{})
	if err != nil {
		t.Fatal(err)
	}
	server, err := l.Accept(ctx)
	if err != nil {
		t.Fatal(err)
	}
	short, cancel := context.WithTimeout(ctx, 10*time.Millisecond)
	defer cancel()
	if _, err := server.AcceptStream(short); !errors.Is(err, context.DeadlineExceeded) {
		t.Error(err)
	}
	if _, err := l.Accept(short); !errors.Is(err, context.DeadlineExceeded) {
		t.Error(err)
	}
	s, _ := c.OpenStream()
	s.Write([]byte("hello"))
	theirs, err := server.AcceptStream(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := theirs.Read(nil); n != 0 || err != nil {
		t.Error(n, err)
	}
	buffer := make([]byte, 5)
	if _, err := io.ReadFull(theirs, buffer); err != nil || string(buffer) != "hello" {
		t.Fatal(string(buffer), err)
	}
	// A read that is waiting ends when the peer closes.
	done := make(chan error)
	go func() {
		_, err := theirs.Read(buffer)
		done <- err
	}()
	c.Close()
	if err := <-done; !errors.Is(err, ErrClosed) {
		t.Error(err)
	}
	if _, err := s.Write([]byte("x")); !errors.Is(err, ErrClosed) {
		t.Error(err)
	}
	if _, err := c.OpenStream(); !errors.Is(err, ErrClosed) {
		t.Error(err)
	}
	if _, err := server.AcceptStream(ctx); !errors.Is(err, ErrClosed) {
		t.Error(err)
	}
	other, _ := server.OpenStream()
	if other != nil {
		t.Error("a stream on a closed connection")
	}
	s.Close()
	if _, err := s.Write(nil); err == nil {
		t.Error("wrote to a closed stream")
	}
	l.Close()
	l.Close()
	if _, err := l.Accept(ctx); !errors.Is(err, ErrClosed) {
		t.Error(err)
	}
}

func TestNobodyThere(t *testing.T) {
	quiet := socket(t)
	defer quiet.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := Dial(ctx, quiet.LocalAddr().String(), Options{}); !errors.Is(err, context.DeadlineExceeded) {
		t.Error(err)
	}
	for _, address := range []string{"nonsense", "300.0.0.1:1"} {
		if _, err := Dial(ctx, address, Options{}); err == nil {
			t.Error(address)
		}
		if _, err := Listen(address, Options{}); err == nil {
			t.Error(address)
		}
	}
}
