package proximity

import (
	_ "embed"
	"encoding/json"
	"math"
	"net/http"
	"strconv"
	"strings"

	"github.com/muratcanozdemir/data_structures/capstone/geohash"
)

//go:embed index.html
var page []byte

const (
	maxRadius = 2_000
	maxItems  = 50
)

type jsonPlace struct {
	Name    string  `json:"name"`
	Kind    string  `json:"kind"`
	X       float64 `json:"x"`
	Y       float64 `json:"y"`
	Lat     float64 `json:"lat"`
	Lon     float64 `json:"lon"`
	Geohash string  `json:"geohash"`
	Metres  float64 `json:"metres,omitempty"`
}

func describe(p Place, metres float64) jsonPlace {
	lat, lon := toLatLon(p.X, p.Y)
	return jsonPlace{p.Name, p.Kind, p.X, p.Y, lat, lon, geohash.Encode(lat, lon, 8), metres}
}

// numbers reads query parameters, refusing anything that is not finite.
func numbers(r *http.Request, names ...string) ([]float64, bool) {
	var out []float64
	for _, name := range names {
		v, err := strconv.ParseFloat(r.URL.Query().Get(name), 64)
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
			return nil, false
		}
		out = append(out, v)
	}
	return out, true
}

func reply(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(value)
}

// Handler serves a map page and the JSON API behind it. Positions are metres on
// the map; /api/nearby also accepts lat and lon.
func (ix *Index) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(page)
	})
	mux.HandleFunc("GET /api/map", func(w http.ResponseWriter, _ *http.Request) {
		reply(w, map[string]any{"vertices": ix.city.Vertices, "streets": ix.city.Streets})
	})
	mux.HandleFunc("GET /api/nearby", func(w http.ResponseWriter, r *http.Request) {
		at, ok := numbers(r, "x", "y", "radius")
		if !ok {
			var geo []float64
			if geo, ok = numbers(r, "lat", "lon", "radius"); ok {
				x, y := toXY(geo[0], geo[1])
				at = []float64{x, y, geo[2]}
			}
		}
		if !ok || at[2] < 0 || at[2] > maxRadius {
			http.Error(w, "need x, y (or lat, lon) and a radius up to 2000", http.StatusBadRequest)
			return
		}
		out := []jsonPlace{}
		for _, n := range ix.Near(at[0], at[1], at[2]) {
			if len(out) < maxItems {
				out = append(out, describe(n.Place, n.Metres))
			}
		}
		reply(w, out)
	})
	mux.HandleFunc("GET /api/complete", func(w http.ResponseWriter, r *http.Request) {
		out := []jsonPlace{}
		if prefix := strings.TrimSpace(r.URL.Query().Get("q")); prefix != "" {
			for _, p := range ix.Complete(prefix, 10) {
				out = append(out, describe(p, 0))
			}
		}
		reply(w, out)
	})
	mux.HandleFunc("GET /api/route", func(w http.ResponseWriter, r *http.Request) {
		at, ok := numbers(r, "fromx", "fromy", "tox", "toy")
		if !ok {
			http.Error(w, "need fromx, fromy, tox and toy", http.StatusBadRequest)
			return
		}
		route, err := ix.Route(at[0], at[1], at[2], at[3], r.URL.Query().Get("algorithm") != "dijkstra")
		if err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		path := make([]Vertex, len(route.Corners))
		for i, c := range route.Corners {
			path[i] = ix.city.Vertices[c]
		}
		reply(w, map[string]any{"path": path, "metres": route.Metres, "expanded": route.Expanded})
	})
	return mux
}
