package search

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/bloom"
	"github.com/muratcanozdemir/data_structures/capstone/lsm"
)

func open(t *testing.T) *lsm.DB {
	t.Helper()
	db, err := lsm.Open(t.TempDir(), lsm.Options{MemtableBytes: 2_000}) // small, to use the disk
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func build(t *testing.T, config CrawlConfig) (*Index, CrawlStats) {
	t.Helper()
	pages, store := open(t), open(t)
	stats, err := Crawl(context.Background(), pages, config)
	if err != nil {
		t.Fatal(err)
	}
	if err := Build(pages, store, nil); err != nil {
		t.Fatal(err)
	}
	ix, err := Open(store, nil)
	if err != nil {
		t.Fatal(err)
	}
	return ix, stats
}

// site serves the given paths as HTML and records what was requested.
type site struct {
	mu       sync.Mutex
	requests []string
	times    []time.Time
}

func (s *site) serve(t *testing.T, pages map[string]string) string {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.requests, s.times = append(s.requests, r.URL.Path), append(s.times, time.Now())
		s.mu.Unlock()
		page, ok := pages[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		if to, ok := strings.CutPrefix(page, "->"); ok {
			http.Redirect(w, r, to, http.StatusFound)
			return
		}
		if r.URL.Path != "/robots.txt" {
			w.Header().Set("Content-Type", "text/html")
		}
		w.Write([]byte(page))
	}))
	t.Cleanup(server.Close)
	return server.URL
}

func urls(t *testing.T, ix *Index, query string) []string {
	t.Helper()
	hits, total, err := ix.Search(query, 100)
	if err != nil {
		t.Fatal(err)
	}
	if total != len(hits) {
		t.Fatalf("%q: total %d, %d hits", query, total, len(hits))
	}
	var out []string
	for _, h := range hits {
		out = append(out, h.URL)
	}
	return out
}

func TestDemoEndToEnd(t *testing.T) {
	var servers [3]*httptest.Server
	var bases [3]string
	var handlers [3]http.Handler
	for i := range servers {
		servers[i] = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			handlers[i].ServeHTTP(w, r)
		}))
		bases[i] = "http://" + servers[i].Listener.Addr().String()
	}
	handlers = DemoSites(bases)
	for _, s := range servers {
		s.Start()
		defer s.Close()
	}
	ix, stats := build(t, CrawlConfig{Seeds: []string{bases[0], bases[1], bases[2]}, Rate: 1000})

	// 18 articles, 3 home pages and the printable copy; the redirect and the
	// three dead links are requested but not stored.
	if stats.Stored != 22 || stats.Redirected != 1 || stats.Failed != 3 || stats.Disallowed != 3 {
		t.Fatalf("stats %+v", stats)
	}
	if ix.meta.Documents != 21 {
		t.Fatalf("%d documents: the copy should merge", ix.meta.Documents)
	}
	if got := urls(t, ix, "robots private"); got != nil {
		t.Fatalf("read a disallowed page: %v", got)
	}
	// The log page, the page that mentions the log and the home page that
	// lists it. The inverted index page has none of the three words in order.
	got := urls(t, ix, `"write ahead log"`)
	if want := []string{bases[1] + "/", bases[1] + "/lsm"}; len(got) != 3 || got[0] != bases[1]+"/wal" ||
		!slices.Contains(got, want[0]) || !slices.Contains(got, want[1]) {
		t.Fatalf("phrase: %v", got)
	}
	if got := urls(t, ix, `"log write"`); got != nil {
		t.Fatalf("matched words out of order: %v", got)
	}
	if got := urls(t, ix, "consensus algorithm"); len(got) < 2 {
		t.Fatalf("consensus: %v", got)
	}
	if got := ix.Suggest("a vector clo", 5); !slices.Contains(got, "a vector clock") {
		t.Fatalf("suggest: %v", got)
	}

	response := httptest.NewRecorder()
	ix.Handler().ServeHTTP(response, httptest.NewRequest("GET", "/api/search?q=bloom", nil))
	if response.Code != 200 || !strings.Contains(response.Body.String(), `"match":true`) {
		t.Fatalf("api: %d %s", response.Code, response.Body)
	}
}

func TestCrawlerStaysPoliteAndInside(t *testing.T) {
	var inside, outside site
	elsewhere := outside.serve(t, map[string]string{"/": "<p>elsewhere</p>"})
	base := inside.serve(t, map[string]string{
		"/robots.txt": "User-agent: other\nDisallow: /\n\nUser-agent: *\nDisallow: /secret\nAllow: /secret/ok\n",
		"/": `<a href="/a">a</a><a href="/a#part">again</a><a href="/secret/no">no</a>` +
			`<a href="/secret/ok">ok</a><a href="` + elsewhere + `/">out</a><a href="/leave">leave</a>` +
			`<a href="/loop">loop</a><a href="mailto:x@example.com">mail</a>`,
		"/a":         `<base href="/deep/"><a href="b">b</a>`,
		"/deep/b":    "<p>bottom</p>",
		"/secret/ok": "<p>allowed</p>",
		"/leave":     "->" + elsewhere + "/",
		"/loop":      "->/loop",
	})
	const rate = 50
	_, stats := build(t, CrawlConfig{Seeds: []string{base}, Rate: rate})

	if len(outside.requests) != 0 {
		t.Fatalf("left the seed host: %v", outside.requests)
	}
	want := []string{"/", "/a", "/deep/b", "/leave", "/loop", "/robots.txt", "/secret/ok"}
	if got := slices.Sorted(slices.Values(inside.requests)); !slices.Equal(got, want) {
		t.Fatalf("requested %v", got)
	}
	if inside.requests[0] != "/robots.txt" || stats.Disallowed != 1 {
		t.Fatalf("robots: %v %+v", inside.requests, stats)
	}
	// Seven requests with no burst take at least six intervals.
	if took := inside.times[len(inside.times)-1].Sub(inside.times[0]); took < 5*time.Second/rate {
		t.Fatalf("too fast: %v", took)
	}
}

func TestCrawlLimitsAndFailures(t *testing.T) {
	var s site
	base := s.serve(t, map[string]string{
		"/":  `<a href="/1">1</a>`,
		"/1": `<a href="/2">2</a>`,
		"/2": `<a href="/3">3</a>`,
	})
	if _, stats := build(t, CrawlConfig{Seeds: []string{base}, Rate: 1000, MaxPages: 2}); stats.Requested != 2 {
		t.Fatalf("max pages: %+v", stats)
	}
	if _, stats := build(t, CrawlConfig{Seeds: []string{base}, Rate: 1000, MaxDepth: 1}); stats.Requested != 2 {
		t.Fatalf("max depth: %+v", stats)
	}

	broken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/robots.txt" {
			t.Errorf("fetched %s without knowing the rules", r.URL.Path)
		}
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer broken.Close()
	if _, stats := build(t, CrawlConfig{Seeds: []string{broken.URL}, Rate: 1000}); stats.Disallowed != 1 {
		t.Fatalf("broken robots.txt: %+v", stats)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	// One request every ten seconds: only cancelling can end this in time.
	if _, err := Crawl(ctx, open(t), CrawlConfig{Seeds: []string{base}, Rate: 0.1}); err != context.DeadlineExceeded {
		t.Fatalf("cancel: %v", err)
	}
}

func TestLinksRaiseRank(t *testing.T) {
	ranks := pageRank([][]int{{2}, {2}, {0}, {2}, nil})
	sum := 0.0
	for _, r := range ranks {
		sum += r
	}
	if math.Abs(sum-1) > 1e-9 || !(ranks[2] > ranks[0] && ranks[0] > ranks[1]) || math.Abs(ranks[1]-ranks[3]) > 1e-12 {
		t.Fatalf("ranks %v, sum %v", ranks, sum)
	}

	// Of two pages saying the same thing, the one linked to wins.
	var s site
	base := s.serve(t, map[string]string{
		"/":        `<a href="/unknown">u</a><a href="/popular">p</a><a href="/x">x</a><a href="/y">y</a>`,
		"/unknown": "<title>One</title>zebra facts",
		"/popular": "<title>Two</title>zebra facts",
		"/x":       `<a href="/popular">see</a>`,
		"/y":       `<a href="/popular">see this</a>`,
	})
	ix, _ := build(t, CrawlConfig{Seeds: []string{base}, Rate: 1000})
	if got := urls(t, ix, "zebra"); !slices.Equal(got, []string{base + "/popular", base + "/unknown"}) {
		t.Fatalf("order %v", got)
	}
}

func TestParseHTML(t *testing.T) {
	doc := parseHTML(`<HTML><head><TITLE>A &amp; B</TITLE><style>p{}</style>
		<script>if (a < b) "<a href=/no>"</script></head><body><!-- <a href=/no> -->
		<p>one</p><p>t<b>w</b>o &lt;tag&gt; 3 < 4</p>
		<a href='/x?a=1&amp;b=2'>x</a> <A HREF=/y>y</a> <a rel="nofollow" href=/no>n</a>`)
	if doc.Title != "A & B" || doc.Text != "one two <tag> 3 < 4 x y n" {
		t.Fatalf("title %q, text %q", doc.Title, doc.Text)
	}
	if !slices.Equal(doc.Links, []string{"/x?a=1&b=2", "/y"}) {
		t.Fatalf("links %v", doc.Links)
	}
	if doc := parseHTML(`<meta name=robots content="noindex,nofollow">`); !doc.NoIndex || !doc.NoLinks {
		t.Fatal("robots meta ignored")
	}
}

func FuzzParseHTML(f *testing.F) {
	f.Add(`<a href="x">y</a><!--<script></`)
	f.Fuzz(func(_ *testing.T, source string) { parseHTML(source) })
}

func TestRobots(t *testing.T) {
	r := parseRobots("User-agent: *\nDisallow: /\n\nUser-agent: DATA-STRUCTURES-SEARCH\n"+
		"Disallow: /p # comment\nAllow: /public\nDisallow: /*.pdf$\nCrawl-delay: 2\n", Agent)
	for path, want := range map[string]bool{
		"/": true, "/private": false, "/public/a": true, "/a.pdf": false, "/a.pdf?x": true,
	} {
		if r.allows(path) != want {
			t.Errorf("%s: allowed=%v", path, !want)
		}
	}
	if r.delay != 2*time.Second {
		t.Errorf("delay %v", r.delay)
	}
}

func TestPostingsRoundTrip(t *testing.T) {
	list := []posting{{0, []int{0, 3, 900}}, {7, []int{1}}, {100000, []int{2, 3}}}
	got, err := decodePostings(encodePostings(list))
	if err != nil || len(got) != len(list) {
		t.Fatal(got, err)
	}
	for i := range got {
		if got[i].doc != list[i].doc || !slices.Equal(got[i].positions, list[i].positions) {
			t.Fatal(got)
		}
	}
	if _, err := decodePostings([]byte{200, 200}); err == nil {
		t.Fatal("accepted damaged postings")
	}
}

func TestBloomNeverForgets(t *testing.T) {
	f := bloom.New(10_000, 0.01)
	var items []string
	for i := range 10_000 {
		items = append(items, strings.Repeat("x", i%50)+"/"+time.Duration(i).String())
		f.Add(items[i])
	}
	for _, item := range items {
		if f.Add(item) {
			t.Fatalf("forgot %q", item)
		}
	}
	wrong := 0
	for i := range 1_000 {
		if !f.Add("other/" + time.Duration(i).String()) {
			wrong++
		}
	}
	if wrong > 30 { // about 1% were asked for
		t.Fatalf("%d false positives", wrong)
	}
}

// FuzzPostings checks that no stored list crashes its decoder.
func FuzzPostings(f *testing.F) {
	f.Add(encodePostings([]posting{{doc: 3, positions: []int{1, 4}}, {doc: 9, positions: []int{2}}}))
	f.Add([]byte{200, 200})
	f.Fuzz(func(t *testing.T, data []byte) { decodePostings(data) })
}

// flaky serves a front page linking to 20 others, of which page requests number
// from through to are refused.
func flaky(t *testing.T, from, to int32) string {
	var pages atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robots.txt" {
			http.NotFound(w, r)
			return
		}
		if n := pages.Add(1); n >= from && n <= to {
			http.Error(w, "busy", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		if r.URL.Path == "/" {
			for i := range 20 {
				fmt.Fprintf(w, "<a href=/p%d>p</a>", i)
			}
		}
		fmt.Fprintf(w, "<p>page %s</p>", r.URL.Path)
	}))
	t.Cleanup(server.Close)
	return server.URL + "/"
}

func TestCrawlerLeavesADownHostAlone(t *testing.T) {
	config := CrawlConfig{Seeds: []string{flaky(t, 2, 1000)}, Rate: 1000,
		BreakerCooldown: 50 * time.Millisecond}
	start := time.Now()
	_, stats := build(t, config)
	// The front page, three failures that open the breaker, and two probes.
	if stats.Requested != 6 || stats.Failed != 5 || stats.Abandoned != 15 {
		t.Fatalf("%+v", stats)
	}
	if took := time.Since(start); took < 2*config.BreakerCooldown {
		t.Fatalf("probed without waiting: %v", took)
	}
}

func TestCrawlerReturnsToAHostThatRecovers(t *testing.T) {
	// Three pages fail and so does the first probe; the second finds it back.
	_, stats := build(t, CrawlConfig{Seeds: []string{flaky(t, 2, 5)}, Rate: 1000,
		BreakerCooldown: 20 * time.Millisecond})
	if stats.Requested != 21 || stats.Failed != 4 || stats.Stored != 17 || stats.Abandoned != 0 {
		t.Fatalf("%+v", stats)
	}
}
