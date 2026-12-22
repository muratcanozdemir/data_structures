package outbox

import (
	"context"
	"encoding/gob"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestDeliversInOrderAndDropsWhatHasNoAddress(t *testing.T) {
	got := make(chan int, 8)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var n int
		if err := gob.NewDecoder(r.Body).Decode(&n); err != nil || r.Method != http.MethodPost {
			t.Errorf("%s: %v", r.Method, err)
		}
		got <- n
	}))
	defer server.Close()

	ctx, cancel := context.WithCancel(context.Background())
	queue := make(chan int, 8)
	for i := range 4 {
		queue <- i
	}
	stopped := make(chan struct{})
	lost := make(chan int, 8)
	go func() {
		defer close(stopped)
		Deliver(ctx, server.Client(), queue, func(n int) (string, any) {
			if n == 1 {
				return "", nil
			}
			return server.URL, n * 10
		}, func(n int, err error) { lost <- n })
	}()
	for _, want := range []int{0, 20, 30} {
		if n := <-got; n != want {
			t.Errorf("received %d, want %d", n, want)
		}
	}
	if n := <-lost; n != 1 {
		t.Errorf("dead letter %d, want 1", n)
	}
	cancel()
	<-stopped
}

func TestWhatCannotBeDeliveredIsADeadLetter(t *testing.T) {
	refusing := httptest.NewServer(http.NotFoundHandler())
	defer refusing.Close()
	gone := httptest.NewServer(http.NotFoundHandler())
	gone.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	queue := make(chan int, 8)
	why := make(chan error, 8)
	go Deliver(ctx, http.DefaultClient, queue, func(n int) (string, any) {
		switch n {
		case 0:
			return refusing.URL, n
		case 1:
			return gone.URL, n
		case 2:
			return "://", n
		}
		return refusing.URL, make(chan int) // gob cannot carry it
	}, func(_ int, err error) { why <- err })
	for i := range 4 {
		queue <- i
		if err := <-why; err == nil {
			t.Error(i, "no reason given")
		}
	}
}
