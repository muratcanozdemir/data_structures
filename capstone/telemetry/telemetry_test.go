package telemetry

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

var (
	testCount = NewCounter("test_total", "A count.", "kind")
	testGauge = NewGauge("test_level", "A level.")
	testTime  = NewHistogram("test_seconds", "A time.")
	testMany  = NewCounter("test_many_total", "Many series.", "id")
)

func TestMetrics(t *testing.T) {
	var all sync.WaitGroup
	for range 8 {
		all.Go(func() { testCount.Inc(`a"b`) })
	}
	all.Wait()
	testCount.Add(-5, `a"b`) // a counter does not go back
	testGauge.Set(3)
	testGauge.Add(-1)
	testTime.Observe(time.Millisecond) // on a bound: that bucket
	testTime.Observe(2 * time.Minute)  // past the last one
	if testCount.Value(`a"b`) != 8 || testGauge.Value() != 2 || testTime.Count() != 2 {
		t.Error(testCount.Value(`a"b`), testGauge.Value(), testTime.Count())
	}
	var text strings.Builder
	if err := WriteMetrics(&text); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"# TYPE test_total counter\n", `test_total{kind="a\"b"} 8`, "test_level 2\n",
		`test_seconds_bucket{le="0.0005"} 0`, `test_seconds_bucket{le="0.001"} 1`,
		`test_seconds_bucket{le="60"} 1`, `test_seconds_bucket{le="+Inf"} 2`, "test_seconds_count 2\n"} {
		if !strings.Contains(text.String(), want) {
			t.Errorf("no %q in:\n%s", want, text.String())
		}
	}
}

func TestLabelsAreBounded(t *testing.T) {
	for i := range maxSeries + 10 {
		testMany.Inc(strconv.Itoa(i))
	}
	if n := len(testMany.m.series); n != maxSeries+1 || testMany.Value("other") != 10 {
		t.Error(n, testMany.Value("other"))
	}
}

func TestMisuseIsLoud(t *testing.T) {
	for name, f := range map[string]func(){
		"same name":    func() { NewCounter("test_total", "") },
		"wrong labels": func() { testCount.Inc() },
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Error(name, "was accepted")
				}
			}()
			f()
		}()
	}
}

func find(t *testing.T, trace, name string) SpanData {
	t.Helper()
	for _, s := range Spans() {
		if s.Trace == trace && s.Name == name {
			return s
		}
	}
	t.Fatalf("no span %q in trace %s", name, trace)
	return SpanData{}
}

// A trace started by a caller goes through two servers.
func TestTraceCrossesServers(t *testing.T) {
	client := &http.Client{Transport: Transport(nil)}
	get := func(ctx context.Context, url string) {
		r, _ := http.NewRequestWithContext(ctx, "GET", url, nil)
		response, err := client.Do(r)
		if err != nil {
			t.Error(err)
			return
		}
		io.Copy(io.Discard, response.Body)
		response.Body.Close()
		if r.Header.Get("Traceparent") != "" {
			t.Error("changed the caller's request")
		}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /keys/{key}", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(503) })
	back := httptest.NewServer(Server(mux))
	defer back.Close()
	front := httptest.NewServer(Server(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		get(r.Context(), back.URL+"/keys/secret")
	})))
	defer front.Close()

	ctx, root := Start(context.Background(), "root")
	get(ctx, front.URL)
	root.End(nil)
	front.Close() // waits for the handlers, so every span is finished
	back.Close()

	trace := root.data.Trace
	sent := find(t, trace, "GET "+strings.TrimPrefix(front.URL, "http://"))
	onward := find(t, trace, "GET "+strings.TrimPrefix(back.URL, "http://"))
	var servers []SpanData
	for _, s := range Spans() {
		if s.Trace == trace && s.Name == "GET" {
			servers = append(servers, s)
		}
	}
	if len(servers) != 2 || sent.Parent != root.data.ID {
		t.Fatalf("%d server spans, sent under %s", len(servers), sent.Parent)
	}
	last, first := servers[0], servers[1] // the inner one ends first
	if first.Parent != sent.ID || onward.Parent != first.ID || last.Parent != onward.ID {
		t.Errorf("parents do not chain: %+v %+v %+v", first, onward, last)
	}
	if last.Attrs["route"] != "/keys/{key}" || last.Error == "" {
		t.Errorf("%+v", last)
	}
	if served.Value("/keys/{key}", "GET", "503") != 1 {
		t.Error("not counted")
	}
}

func TestDebugPaths(t *testing.T) {
	upstream := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "upstream") })
	get := func(h http.Handler, path string) string {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		return w.Body.String()
	}
	get(Server(upstream), "/")
	if got := get(Server(upstream), "/debug/metrics"); !strings.Contains(got, "http_server_requests_total") {
		t.Error(got)
	}
	if got := get(Server(upstream), "/debug/traces"); !strings.HasPrefix(got, "[{") {
		t.Error(got)
	}
	if got := get(Server(Proxy(upstream)), "/debug/metrics"); got != "upstream" {
		t.Error("took a path from the upstream:", got)
	}
}

func TestBackgroundAndBadParents(t *testing.T) {
	before := len(Spans())
	h := Server(http.NotFoundHandler())
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("POST", "/raft/0", nil))
	if len(Spans()) != before && before < kept {
		t.Error("traced a message between servers")
	}
	for _, bad := range []string{"", "00-xyz-1-01", "00-" + strings.Repeat("0", 32) + "-" + strings.Repeat("1", 16) + "-01"} {
		if ctx := extract(context.Background(), bad); ctx != context.Background() {
			t.Errorf("accepted %q", bad)
		}
	}
	if ctx, span := Child(context.Background(), "x"); span != nil || header(ctx) != "" {
		t.Error("traced without a trace")
	}
	var none *Span
	none.Set("a", "b")
	none.End(nil)
}

func TestOldSpansAreDropped(t *testing.T) {
	for i := range kept + 5 {
		_, s := Start(context.Background(), strconv.Itoa(i))
		s.End(nil)
		s.End(errors.New("late"))
		s.Set("late", "too")
	}
	spans := Spans()
	if len(spans) != kept || spans[0].Name != "5" || spans[kept-1].Name != strconv.Itoa(kept+4) || spans[0].Error != "" {
		t.Error(len(spans), spans[0].Name, spans[len(spans)-1].Name)
	}
}

func TestReport(t *testing.T) {
	ctx, outer := Start(context.Background(), "outer")
	_, inner := Start(ctx, "inner")
	inner.End(errors.New("broke"))
	outer.End(nil)
	testCount.Inc("reported")
	var text strings.Builder
	write(&text)
	out := text.String()
	if !strings.Contains(out, "outer ") || !strings.Contains(out, "\n  inner ") ||
		!strings.Contains(out, `error="broke"`) || !strings.Contains(out, `test_total{kind="reported"} 1`) ||
		strings.Contains(out, "le=") {
		t.Error(out)
	}
	t.Setenv("CAPSTONE_TELEMETRY", "")
	Report()
}

var testOp = NewOperation("test_op", "A step.")

func TestOperation(t *testing.T) {
	broke := errors.New("broke")
	testOp.Time()(nil)
	ctx, outer := testOp.Trace(context.Background())
	_, inner := testOp.Within(ctx)
	inner(&broke)
	outer(nil)
	_, untraced := testOp.Within(context.Background())
	untraced(nil)
	if testOp.Total("ok") != 3 || testOp.Total("error") != 1 || testOp.took.Count() != 4 {
		t.Error(testOp.Total("ok"), testOp.Total("error"), testOp.took.Count())
	}
	spans := Spans()
	last := spans[len(spans)-2:]
	if last[0].Parent != last[1].ID || last[0].Error != "broke" || last[1].Name != "test_op" {
		t.Errorf("%+v", last)
	}
}
