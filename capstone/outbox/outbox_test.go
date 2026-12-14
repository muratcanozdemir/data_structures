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
	go func() {
		defer close(stopped)
		Deliver(ctx, server.Client(), queue, func(n int) (string, any) {
			if n == 1 {
				return "", nil
			}
			return server.URL, n * 10
		})
	}()
	for _, want := range []int{0, 20, 30} {
		if n := <-got; n != want {
			t.Errorf("received %d, want %d", n, want)
		}
	}
	cancel()
	<-stopped
}
