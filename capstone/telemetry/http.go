package telemetry

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

var (
	served = NewCounter("http_server_requests_total", "Requests answered.", "route", "method", "code")
	took   = NewHistogram("http_server_seconds", "Time to answer a request.", "route")
	active = NewGauge("http_server_in_flight", "Requests being answered.")
	sent   = NewCounter("http_client_requests_total", "Requests sent; code is error if none came back.", "method", "code")
	waited = NewHistogram("http_client_seconds", "Time until an answer to a request began.")
)

// proxy marks a handler whose paths all belong to something else.
type proxy struct{ http.Handler }

// Proxy says that a handler forwards any path, so Server must not take the
// ones under /debug/ for itself.
func Proxy(h http.Handler) http.Handler { return proxy{h} }

// Server counts and traces the requests a handler answers. It also serves the
// metrics at /debug/metrics and the latest spans at /debug/traces, unless the
// handler is a Proxy. Neither has any access control.
func Server(next http.Handler) http.Handler {
	_, forwards := next.(proxy)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !forwards && r.Method == http.MethodGet {
			switch r.URL.Path {
			case "/debug/metrics":
				w.Header().Set("Content-Type", "text/plain; version=0.0.4")
				WriteMetrics(w)
				return
			case "/debug/traces":
				w.Header().Set("Content-Type", "application/json")
				json.NewEncoder(w).Encode(Spans())
				return
			}
		}
		start := time.Now()
		ctx := extract(r.Context(), r.Header.Get("Traceparent"))
		var span *Span
		// Messages that servers send each other all the time would push
		// everything else out, so they are traced only as part of a trace.
		if background(r.URL.Path) {
			ctx, span = Child(ctx, r.Method)
		} else {
			ctx, span = Start(ctx, r.Method)
		}
		r = r.WithContext(ctx)
		answer := &recorder{ResponseWriter: w}
		active.Add(1)
		defer func() { // also when the handler panics, as a proxy does to abort
			active.Add(-1)
			route, code := pattern(r), answer.code
			if code == 0 {
				code = http.StatusOK
			}
			served.Inc(route, method(r.Method), strconv.Itoa(code))
			took.Since(start, route)
			// The route and not the path: paths hold keys.
			span.Set("route", route)
			span.Set("code", strconv.Itoa(code))
			var err error
			if code >= 500 {
				err = errors.New(http.StatusText(code))
			}
			span.End(err)
		}()
		next.ServeHTTP(answer, r)
	})
}

func background(path string) bool {
	return strings.Contains(path, "/raft/") || strings.Contains(path, "/internal/") || strings.Contains(path, "gossip")
}

// pattern is the route that a ServeMux matched, without its method.
func pattern(r *http.Request) string {
	if _, path, ok := strings.Cut(r.Pattern, " "); ok {
		return path
	}
	return r.Pattern
}

// method keeps what a client may make up out of the labels.
func method(m string) string {
	if slices.Contains([]string{"GET", "HEAD", "POST", "PUT", "DELETE", "PATCH", "OPTIONS"}, m) {
		return m
	}
	return "other"
}

// recorder remembers the status of an answer. http.ResponseController reaches
// the writer underneath through Unwrap, to take over a connection say.
type recorder struct {
	http.ResponseWriter
	code int
}

func (r *recorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

func (r *recorder) WriteHeader(code int) {
	if r.code == 0 && (code >= 200 || code == http.StatusSwitchingProtocols) {
		r.code = code
	}
	r.ResponseWriter.WriteHeader(code)
}

func (r *recorder) Flush() { http.NewResponseController(r.ResponseWriter).Flush() }

// Transport counts the requests sent through next, or through the default
// transport if it is nil. A request whose context is traced gets a span and
// carries the trace to the server.
func Transport(next http.RoundTripper) http.RoundTripper {
	if next == nil {
		next = http.DefaultTransport
	}
	return transport{next}
}

type transport struct{ next http.RoundTripper }

func (t transport) RoundTrip(r *http.Request) (*http.Response, error) {
	start := time.Now()
	ctx, span := Child(r.Context(), r.Method+" "+r.URL.Host)
	if span != nil {
		r = r.Clone(ctx) // a RoundTripper must leave the request as it was
		r.Header.Set("Traceparent", header(ctx))
	}
	response, err := t.next.RoundTrip(r)
	code := "error"
	if err == nil {
		code = strconv.Itoa(response.StatusCode)
	}
	sent.Inc(method(r.Method), code)
	waited.Since(start)
	span.Set("code", code)
	span.End(err)
	return response, err
}

// CloseIdleConnections lets http.Client close those of the transport beneath.
func (t transport) CloseIdleConnections() {
	if c, ok := t.next.(interface{ CloseIdleConnections() }); ok {
		c.CloseIdleConnections()
	}
}
