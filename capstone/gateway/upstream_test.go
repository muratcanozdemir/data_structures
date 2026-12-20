package gateway

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"time"
)

// alone runs one gateway in front of upstream, with a clock that moves only when
// the test says so. Timeouts run on the real clock.
func alone(t *testing.T, upstream http.HandlerFunc, routes ...Route) (g *Gateway, url string, pass func(time.Duration)) {
	t.Helper()
	server := httptest.NewServer(upstream)
	t.Cleanup(server.Close)
	for i := range routes {
		routes[i].Upstream, routes[i].Rate, routes[i].Burst = server.URL, 1000, 1000
	}
	var passed atomic.Int64
	start := time.Unix(1_000_000, 0)
	g, err := New("g", Config{Gateways: map[string]string{"g": "127.0.0.1:1"}, Routes: routes},
		Options{Now: func() time.Time { return start.Add(time.Duration(passed.Load())) }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(g.Close)
	public := httptest.NewServer(g)
	t.Cleanup(public.Close)
	return g, public.URL, func(d time.Duration) { passed.Add(int64(d)) }
}

func status(t *testing.T, url string) int {
	t.Helper()
	response, _ := get(t, url, "")
	return response.StatusCode
}

// stall answers only once the gateway has given up, or the test is over.
func stall(t *testing.T) (wait func(*http.Request), release func()) {
	done := make(chan struct{})
	var released atomic.Bool
	release = func() {
		if released.CompareAndSwap(false, true) {
			close(done)
		}
	}
	t.Cleanup(release)
	return func(r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-done:
		}
	}, release
}

func TestBreakerOpensAndRecovers(t *testing.T) {
	var code, hits atomic.Int64
	code.Store(http.StatusServiceUnavailable)
	_, url, pass := alone(t, func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(int(code.Load()))
	}, Route{Prefix: "/", BreakAfter: 3, CooldownMs: 2000})

	for range 3 {
		if got := status(t, url); got != http.StatusServiceUnavailable {
			t.Fatalf("status %d from a failing upstream", got)
		}
	}
	response, body := get(t, url, "")
	if response.StatusCode != http.StatusServiceUnavailable || response.Header.Get("Retry-After") != "2" ||
		!strings.Contains(body, "upstream is failing") || hits.Load() != 3 {
		t.Fatalf("open breaker: %d %q %q after %d calls", response.StatusCode, response.Header.Get("Retry-After"), body, hits.Load())
	}

	pass(2 * time.Second)
	code.Store(http.StatusOK)
	for range 2 {
		if got := status(t, url); got != http.StatusOK {
			t.Fatalf("status %d after the upstream came back", got)
		}
	}
}

// An error of the application is its own answer, not a sign that it is down.
func TestOrdinaryErrorsDoNotBreak(t *testing.T) {
	_, url, _ := alone(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}, Route{Prefix: "/", BreakAfter: 1})
	for range 3 {
		if got := status(t, url); got != http.StatusInternalServerError {
			t.Fatalf("status %d", got)
		}
	}
}

func TestSilentUpstream(t *testing.T) {
	wait, _ := stall(t)
	_, url, _ := alone(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/half/" {
			w.Header().Set("Content-Length", "100")
			io.WriteString(w, "half")
			w.(http.Flusher).Flush()
		}
		wait(r)
	}, Route{Prefix: "/", TimeoutMs: 100, BreakAfter: 1},
		Route{Prefix: "/half/", TimeoutMs: 100, BreakAfter: 1},
		Route{Prefix: "/cached/", TimeoutMs: 100, CacheMs: 1000})

	if got := status(t, url+"/"); got != http.StatusGatewayTimeout {
		t.Fatalf("status %d, want a gateway timeout", got)
	}
	if got := status(t, url+"/"); got != http.StatusServiceUnavailable {
		t.Fatalf("status %d, want the breaker open", got)
	}

	// On a reused connection the client would quietly send the request again.
	once := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}
	if response, err := once.Get(url + "/half/"); err == nil {
		defer response.Body.Close()
		if body, err := io.ReadAll(response.Body); err == nil {
			t.Fatalf("an answer that broke off looked complete: %d %q", response.StatusCode, body)
		}
	}
	if got := status(t, url+"/half/"); got != http.StatusServiceUnavailable {
		t.Fatalf("status %d, want the breaker open after half an answer", got)
	}
}

func TestInFlightLimit(t *testing.T) {
	wait, release := stall(t)
	arrived := make(chan struct{}, 8)
	_, url, _ := alone(t, func(_ http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/slow/" {
			arrived <- struct{}{}
			wait(r)
		}
	}, Route{Prefix: "/slow/", MaxInFlight: 2}, Route{Prefix: "/"})

	finished := make(chan int, 2)
	for range 2 {
		go func() {
			response, err := http.Get(url + "/slow/")
			if err != nil {
				finished <- 0
				return
			}
			response.Body.Close()
			finished <- response.StatusCode
		}()
		<-arrived
	}
	response, body := get(t, url+"/slow/", "")
	if response.StatusCode != http.StatusServiceUnavailable || response.Header.Get("Retry-After") != "1" ||
		!strings.Contains(body, "in flight") {
		t.Fatalf("over the limit: %d %q", response.StatusCode, body)
	}
	if got := status(t, url+"/"); got != http.StatusOK {
		t.Fatalf("another route: status %d", got)
	}
	release()
	for range 2 {
		if got := <-finished; got != http.StatusOK {
			t.Fatalf("a request within the limit: status %d", got)
		}
	}
	if got := status(t, url+"/slow/"); got != http.StatusOK {
		t.Fatalf("after the slots were freed: status %d", got)
	}
}

// Neither a client that is slow to send nor one that breaks off says anything
// about the upstream.
func TestClientsDoNotTripTheBreaker(t *testing.T) {
	_, url, _ := alone(t, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.Write(body)
	}, Route{Prefix: "/", TimeoutMs: 200, BreakAfter: 1})

	reader, writer := io.Pipe()
	go func() {
		for range 3 {
			time.Sleep(300 * time.Millisecond)
			io.WriteString(writer, "slow ")
		}
		writer.Close()
	}()
	response, err := http.Post(url, "text/plain", reader)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(response.Body)
	response.Body.Close()
	if response.StatusCode != http.StatusOK || string(body) != "slow slow slow " {
		t.Fatalf("a slow upload: %d %q", response.StatusCode, body)
	}

	broken := io.MultiReader(strings.NewReader("some"), iotest.ErrReader(errors.New("gave up")))
	if response, err := http.Post(url, "text/plain", broken); err == nil {
		response.Body.Close()
	}
	if got := status(t, url); got != http.StatusOK {
		t.Fatalf("status %d after a client broke off", got)
	}
}
