package gateway

import (
	"context"
	"errors"
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/breaker"
)

// errSilent is why a request was cancelled when its upstream stopped responding.
var errSilent = errors.New("upstream timed out")

type callKey struct{}

// watch cancels a request when the gateway has waited too long on the upstream.
// It does not count time spent waiting on the client: a client that is slow to
// send or to read must not look like a failing upstream.
type watch struct {
	timeout time.Duration
	cancel  context.CancelCauseFunc

	mu       sync.Mutex
	timer    *time.Timer
	answered bool // the response headers are in
}

// arm starts the clock, afresh if it was running.
func (w *watch) arm() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.timer == nil {
		w.timer = time.AfterFunc(w.timeout, func() { w.cancel(errSilent) })
	} else {
		w.timer.Reset(w.timeout)
	}
}

func (w *watch) disarm() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.timer.Stop()
}

// upload runs or stops the clock while the request is being sent. Once there is
// an answer the clock belongs to the reads of its body.
func (w *watch) upload(running bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	switch {
	case w.answered:
	case running:
		w.timer.Reset(w.timeout)
	default:
		w.timer.Stop()
	}
}

func (w *watch) headers() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.answered = true
	w.timer.Stop()
}

// requestBody stops the clock while the client is being read.
type requestBody struct {
	io.ReadCloser
	watch *watch
	call  *breaker.Call
}

func (b requestBody) Read(p []byte) (int, error) {
	b.watch.upload(false)
	defer b.watch.upload(true)
	n, err := b.ReadCloser.Read(p)
	if err != nil && err != io.EOF {
		b.call.Drop() // the client's fault, whatever the upstream does next
	}
	return n, err
}

// responseBody runs the clock while the upstream is being read, and tells the
// breaker how the answer ended.
type responseBody struct {
	io.ReadCloser
	watch  *watch
	ctx    context.Context // of the upstream request
	call   *breaker.Call
	failed bool // the upstream's status already says so
	now    func() time.Time
}

func (b *responseBody) Read(p []byte) (int, error) {
	b.watch.arm()
	n, err := b.ReadCloser.Read(p)
	b.watch.disarm()
	switch {
	case err == nil:
	case errors.Is(context.Cause(b.ctx), errSilent):
		b.call.Failure(b.now())
		err = errSilent
	case b.ctx.Err() != nil: // the client gave up
		b.call.Drop()
	case err != io.EOF || b.failed:
		b.call.Failure(b.now())
	default:
		b.call.Success()
	}
	return n, err
}

func (b *responseBody) Close() error {
	defer b.watch.cancel(nil)
	if b.failed {
		b.call.Failure(b.now())
	}
	return b.ReadCloser.Close()
}

// guard is the way to an upstream: it times the exchange and reports it to the
// route's breaker, both of which arrive with the request.
type guard struct {
	next    http.RoundTripper
	timeout time.Duration
	now     func() time.Time
}

func (g guard) RoundTrip(r *http.Request) (*http.Response, error) {
	client := r.Context() // done only if the client gives up
	call := client.Value(callKey{}).(*breaker.Call)
	ctx, cancel := context.WithCancelCause(client)
	w := &watch{timeout: g.timeout, cancel: cancel}
	w.arm()
	r = r.WithContext(ctx)
	if r.Body != nil && r.Body != http.NoBody {
		r.Body = requestBody{r.Body, w, call}
	}
	response, err := g.next.RoundTrip(r)
	w.headers()
	if err != nil {
		if errors.Is(context.Cause(ctx), errSilent) {
			err = errSilent
			call.Failure(g.now())
		} else if client.Err() == nil {
			call.Failure(g.now())
		}
		cancel(nil)
		return nil, err
	}
	failed := response.StatusCode == http.StatusBadGateway ||
		response.StatusCode == http.StatusServiceUnavailable ||
		response.StatusCode == http.StatusGatewayTimeout
	switch {
	case response.StatusCode == http.StatusSwitchingProtocols:
		// The body is now the connection itself, which the proxy writes to, so
		// it is left unwrapped and untimed. The context ends with the request.
		call.Success()
		return response, nil
	case !failed:
		call.Answered()
	}
	response.Body = &responseBody{response.Body, w, ctx, call, failed, g.now}
	return response, nil
}
