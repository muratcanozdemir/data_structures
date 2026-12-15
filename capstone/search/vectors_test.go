package search

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

// topics stands in for a model: it knows which words are about the same thing.
// Each sentence is a stretch of its own.
type topics struct{ documents atomic.Int64 }

var topicOf = map[string]int{
	"consensus": 0, "agreement": 0, "leader": 0, "raft": 0, "paxos": 0,
	"bread": 1, "loaf": 1, "flour": 1, "yeast": 1,
	"car": 2, "automobile": 2,
}

func (*topics) Dims() int { return 4 }

func (*topics) Query(text string) []float32 {
	out := []float32{0, 0, 0, 0.1} // never quite nothing
	for _, t := range tokenize(text) {
		if topic, ok := topicOf[t.term]; ok {
			out[topic]++
		}
	}
	return out
}

func (m *topics) Document(title, text string) [][]float32 {
	m.documents.Add(1)
	var out [][]float32
	for sentence := range strings.SplitSeq(text, ".") {
		out = append(out, m.Query(title+" "+sentence))
	}
	return out
}

func list(hits []Hit) []string {
	var out []string
	for _, h := range hits {
		out = append(out, h.URL[strings.LastIndex(h.URL, "/"):])
	}
	return out
}

func TestSearchByMeaning(t *testing.T) {
	var s site
	base := s.serve(t, map[string]string{
		"/":      `<a href="/raft">r</a><a href="/paxos">p</a><a href="/bread">b</a>`,
		"/raft":  "<title>Raft</title>a leader is chosen",
		"/paxos": "<title>Paxos</title>reaching consensus",
		// One stretch of this page is about something else.
		"/bread": "<title>Baking</title>flour and yeast. my car. more flour",
	})
	pages, into := open(t), open(t)
	if _, err := Crawl(t.Context(), pages, CrawlConfig{Seeds: []string{base}, Rate: 1000}); err != nil {
		t.Fatal(err)
	}
	model := &topics{}
	if err := Build(pages, into, model); err != nil {
		t.Fatal(err)
	}
	ix, err := Open(into, model)
	if err != nil {
		t.Fatal(err)
	}

	// No page says "automobile", and only one stretch of one is about cars.
	if exact, _, _ := ix.Search("automobile", 10); len(exact) != 0 {
		t.Fatal(exact)
	}
	hits, err := ix.Nearest("automobile", 10)
	if err != nil || !slices.Equal(list(hits), []string{"/bread"}) {
		t.Fatal(list(hits), err)
	}

	hits, ok, err := ix.Similar(base+"/raft", 10)
	if err != nil || !ok || !slices.Equal(list(hits), []string{"/paxos"}) {
		t.Fatal(list(hits), ok, err)
	}
	if _, ok, _ := ix.Similar(base+"/nowhere", 10); ok {
		t.Fatal("found a page that was never crawled")
	}

	// Building again reads no unchanged page a second time.
	before := model.documents.Load()
	if err := Build(pages, into, model); err != nil {
		t.Fatal(err)
	}
	if after := model.documents.Load(); after != before || before != 4 {
		t.Fatalf("%d documents read, then %d", before, after-before)
	}

	// Without a model the keywords still work, and say what is missing.
	plain, err := Open(into, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := plain.Nearest("car", 10); !errors.Is(err, ErrNoModel) {
		t.Fatal(err)
	}
	for path, want := range map[string]int{
		"/api/search?q=leader":              http.StatusOK,
		"/api/search?q=leader&mode=meaning": http.StatusNotImplemented,
		"/api/similar?url=x":                http.StatusNotImplemented,
	} {
		w := httptest.NewRecorder()
		plain.Handler().ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != want {
			t.Errorf("%s: %d", path, w.Code)
		}
	}

	// An index built without one cannot be opened with one.
	other := open(t)
	if err := Build(pages, other, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(other, model); err == nil {
		t.Fatal("opened an index with no vectors")
	}
}

func TestFuse(t *testing.T) {
	hit := func(doc int) Hit { return Hit{doc: doc} }
	// 2 is second in both lists; 0 and 1 are each first in one.
	got := fuse(10, []Hit{hit(0), hit(2), hit(3)}, []Hit{hit(1), hit(2)})
	var docs []int
	for _, h := range got {
		docs = append(docs, h.doc)
	}
	if !slices.Equal(docs, []int{2, 0, 1, 3}) {
		t.Fatal(docs)
	}
	if want := 2.0 / (fuseK + 2); got[0].Score != want {
		t.Fatalf("score %v, want %v", got[0].Score, want)
	}
	if got := fuse(2, []Hit{hit(0), hit(1)}, []Hit{hit(2)}); len(got) != 2 {
		t.Fatal(got)
	}
	if got := fuse(5, nil, nil); len(got) != 0 {
		t.Fatal(got)
	}
}

func TestHybrid(t *testing.T) {
	var s site
	base := s.serve(t, map[string]string{
		"/":      `<a href="/raft">r</a><a href="/paxos">p</a><a href="/bread">b</a>`,
		"/raft":  "<title>Raft</title>a leader is chosen. agreement on the log",
		"/paxos": "<title>Paxos</title>reaching consensus",
		"/bread": "<title>Baking</title>flour and yeast",
	})
	pages, into := open(t), open(t)
	if _, err := Crawl(t.Context(), pages, CrawlConfig{Seeds: []string{base}, Rate: 1000}); err != nil {
		t.Fatal(err)
	}
	model := &topics{}
	if err := Build(pages, into, model); err != nil {
		t.Fatal(err)
	}
	ix, err := Open(into, model)
	if err != nil {
		t.Fatal(err)
	}

	// Only /raft says "agreement"; /paxos is about the same thing without it.
	// Words alone find one, meaning alone ranks them by closeness, and both
	// together put the page with the word first and still keep the other.
	hits, err := ix.Hybrid("agreement", 10)
	if err != nil || !slices.Equal(list(hits), []string{"/raft", "/paxos"}) {
		t.Fatal(list(hits), err)
	}
	// No page says "automobile": the words list is empty, meaning still answers.
	hits, err = ix.Hybrid("automobile", 10)
	if err != nil || len(hits) != 0 {
		t.Fatal(list(hits), err)
	}
	if hits, _ := ix.Hybrid("agreement", 1); len(hits) != 1 {
		t.Fatal(list(hits))
	}

	w := httptest.NewRecorder()
	ix.Handler().ServeHTTP(w, httptest.NewRequest("GET", "/api/search?q=agreement&mode=hybrid", nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "/paxos") {
		t.Fatal(w.Code, w.Body.String())
	}

	plain, err := Open(into, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := plain.Hybrid("agreement", 10); !errors.Is(err, ErrNoModel) {
		t.Fatal(err)
	}
	w = httptest.NewRecorder()
	plain.Handler().ServeHTTP(w, httptest.NewRequest("GET", "/api/search?q=agreement&mode=hybrid", nil))
	if w.Code != http.StatusNotImplemented {
		t.Fatal(w.Code)
	}
}
