package outbox

import (
	"bytes"
	"context"
	"encoding/gob"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"
)

// A message too large for one request arrives whole, and one sent after it is
// not held up behind it.
func TestLargeMessage(t *testing.T) {
	var assembler Assembler
	got := make(chan []byte, 2)
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(offsetHeader) == "0" {
			<-release // the large one waits here until the small one is in
		}
		data, whole, err := assembler.Read(w, r, 4*PartSize)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if !whole {
			return
		}
		var message []byte
		if err := gob.NewDecoder(bytes.NewReader(data)).Decode(&message); err != nil {
			t.Error(err)
		}
		got <- message
	}))
	defer server.Close()
	ctx, cancel := context.WithCancel(context.Background())
	queue := make(chan []byte, 3)
	done := make(chan struct{})
	dead := make(chan error, 3)
	go func() {
		defer close(done)
		Deliver(ctx, server.Client(), queue, func(m []byte) (string, any) { return server.URL, m },
			func(_ []byte, err error) { dead <- err })
	}()
	large := bytes.Repeat([]byte("large"), PartSize/2)
	queue <- large
	queue <- large // dropped: the first is still on its way
	queue <- []byte("small")
	receive := func() []byte {
		select {
		case m := <-got:
			return m
		case <-time.After(10 * time.Second):
			t.Fatal("nothing arrived")
			return nil
		}
	}
	if m := receive(); string(m) != "small" {
		t.Fatalf("got %d bytes first, want the small message", len(m))
	}
	close(release)
	if m := receive(); !bytes.Equal(m, large) {
		t.Fatalf("got %d bytes, want %d", len(m), len(large))
	}
	if err := <-dead; err != errBusy {
		t.Fatalf("dead letter: %v", err)
	}
	cancel()
	<-done
}

func TestAssemblerRefuses(t *testing.T) {
	var assembler Assembler
	read := func(stream string, offset, total int, part string) (string, bool, error) {
		r := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader([]byte(part)))
		r.Header.Set(streamHeader, stream)
		r.Header.Set(offsetHeader, strconv.Itoa(offset))
		r.Header.Set(totalHeader, strconv.Itoa(total))
		message, whole, err := assembler.Read(httptest.NewRecorder(), r, 10)
		return string(message), whole, err
	}
	for _, bad := range []struct {
		name          string
		offset, total int
		part          string
	}{
		{"over the limit", 0, 11, "abc"},
		{"longer than it said", 0, 2, "abc"},
		{"a part with none before it", 3, 6, "def"},
	} {
		if _, _, err := read("s", bad.offset, bad.total, bad.part); err == nil {
			t.Errorf("%s: accepted", bad.name)
		}
	}
	// A sender that gave up starts again, and two senders do not mix.
	read("s", 0, 6, "xyz")
	read("s", 0, 6, "abc")
	read("t", 0, 6, "123")
	if message, whole, err := read("s", 3, 6, "def"); !whole || err != nil || message != "abcdef" {
		t.Fatalf("got %q, %v, %v", message, whole, err)
	}
	for i := range 3 * maxStreams {
		read(strconv.Itoa(i), 0, 6, "abc")
	}
	if n := len(assembler.unready); n > maxStreams {
		t.Fatalf("%d unfinished messages are kept", n)
	}
}
