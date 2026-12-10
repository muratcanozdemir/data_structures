package search

import (
	_ "embed"
	"encoding/json"
	"net/http"
	"strings"
	"sync"

	"github.com/muratcanozdemir/data_structures/capstone/sketch"
)

//go:embed index.html
var searchPage []byte

const (
	maxQuery = 200 // bytes
	results  = 10
)

func reply(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(value)
}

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
		hits, total, err := ix.Search(q, results)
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
		reply(w, map[string]any{"total": total, "hits": hits})
	})
	mux.HandleFunc("GET /api/suggest", func(w http.ResponseWriter, r *http.Request) {
		q, ok := query(w, r)
		if !ok {
			return
		}
		reply(w, append([]string{}, ix.Suggest(q, 8)...))
	})
	mux.HandleFunc("GET /api/stats", func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		distinct := queries.Count()
		mu.Unlock()
		reply(w, map[string]any{"documents": ix.meta.Documents, "terms": len(ix.terms),
			"links": ix.meta.Links, "distinctQueries": distinct})
	})
	return mux
}
