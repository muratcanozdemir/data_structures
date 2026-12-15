package search

import (
	_ "embed"
	"errors"
	"net/http"
	"strings"
	"sync"

	"github.com/muratcanozdemir/data_structures/capstone/jsonhttp"
	"github.com/muratcanozdemir/data_structures/capstone/sketch"
)

//go:embed index.html
var searchPage []byte

const (
	maxQuery = 200 // bytes
	results  = 10
)

// Handler serves the search page and the JSON API behind it.
func (ix *Index) Handler() http.Handler {
	var mu sync.Mutex
	queries := sketch.NewHyperLogLog() // how many different searches, in 4 KiB
	query := func(w http.ResponseWriter, r *http.Request) (string, bool) {
		q := r.URL.Query().Get("q")
		if len(q) > maxQuery {
			http.Error(w, "query too long", http.StatusBadRequest)
			return "", false
		}
		return q, true
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(searchPage)
	})
	mux.HandleFunc("GET /api/search", func(w http.ResponseWriter, r *http.Request) {
		q, ok := query(w, r)
		if !ok {
			return
		}
		var hits []Hit
		var total int
		var err error
		switch r.URL.Query().Get("mode") {
		case "meaning":
			hits, err = ix.Nearest(q, results)
			total = len(hits)
		case "hybrid":
			hits, err = ix.Hybrid(q, results)
			total = len(hits)
		default:
			hits, total, err = ix.Search(q, results)
		}
		if errors.Is(err, ErrNoModel) {
			http.Error(w, err.Error(), http.StatusNotImplemented)
			return
		}
		if err != nil {
			http.Error(w, "search failed", http.StatusInternalServerError)
			return
		}
		if terms, _ := parseQuery(q); len(terms) > 0 {
			mu.Lock()
			queries.Add(strings.Join(terms, " "))
			mu.Unlock()
		}
		if hits == nil {
			hits = []Hit{}
		}
		jsonhttp.Reply(w, map[string]any{"total": total, "hits": hits})
	})
	mux.HandleFunc("GET /api/similar", func(w http.ResponseWriter, r *http.Request) {
		hits, ok, err := ix.Similar(r.URL.Query().Get("url"), results)
		switch {
		case errors.Is(err, ErrNoModel):
			http.Error(w, err.Error(), http.StatusNotImplemented)
		case err != nil:
			http.Error(w, "search failed", http.StatusInternalServerError)
		case !ok:
			http.Error(w, "no such page", http.StatusNotFound)
		default:
			if hits == nil {
				hits = []Hit{}
			}
			jsonhttp.Reply(w, map[string]any{"total": len(hits), "hits": hits})
		}
	})
	mux.HandleFunc("GET /api/suggest", func(w http.ResponseWriter, r *http.Request) {
		q, ok := query(w, r)
		if !ok {
			return
		}
		jsonhttp.Reply(w, append([]string{}, ix.Suggest(q, 8)...))
	})
	mux.HandleFunc("GET /api/stats", func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		distinct := queries.Count()
		mu.Unlock()
		jsonhttp.Reply(w, map[string]any{"documents": ix.meta.Documents, "terms": len(ix.terms),
			"links": ix.meta.Links, "distinctQueries": distinct, "meaning": ix.model != nil})
	})
	return mux
}
