package proximity

import (
	"errors"
	"math"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestNearMatchesBruteForce(t *testing.T) {
	city := Generate(30, 30, 1)
	ix, rng := NewIndex(city), rand.New(rand.NewPCG(1, 1))
	for range 200 {
		x, y, radius := rng.Float64()*3000, rng.Float64()*3000, rng.Float64()*500
		want := 0
		for _, p := range city.Places {
			if math.Hypot(p.X-x, p.Y-y) <= radius {
				want++
			}
		}
		if got := ix.Near(x, y, radius); len(got) != want {
			t.Fatalf("found %d places, want %d", len(got), want)
		}
		nearest, _ := ix.corners.Nearest(x, y)
		for i, v := range city.Vertices {
			if len(ix.edges[i]) > 0 && math.Hypot(v.X-x, v.Y-y) < math.Hypot(nearest.X-x, nearest.Y-y)-1e-9 {
				t.Fatal("a closer corner exists")
			}
		}
	}
}

func TestComplete(t *testing.T) {
	city := Generate(30, 30, 2)
	ix := NewIndex(city)
	for _, prefix := range []string{"Ha", "el", "zzz"} {
		want := 0
		for _, p := range city.Places {
			if strings.HasPrefix(strings.ToLower(p.Name), strings.ToLower(prefix)) {
				want++
			}
		}
		if got := ix.Complete(prefix, 1000); len(got) != want {
			t.Fatalf("%q: %d matches, want %d", prefix, len(got), want)
		}
	}
}

// A* must find routes exactly as short as Dijkstra's while searching less, and
// the "unreachable" shortcut must agree with an exhaustive search.
func TestRoutes(t *testing.T) {
	city := Generate(30, 30, 3)
	ix, rng := NewIndex(city), rand.New(rand.NewPCG(2, 2))
	var star, plain, found int
	for range 200 {
		x1, y1, x2, y2 := rng.Float64()*3000, rng.Float64()*3000, rng.Float64()*3000, rng.Float64()*3000
		a, errA := ix.Route(x1, y1, x2, y2, true)
		d, errD := ix.Route(x1, y1, x2, y2, false)
		if errors.Is(errA, ErrUnreachable) != errors.Is(errD, ErrUnreachable) {
			t.Fatal("algorithms disagree on reachability")
		}
		if errA != nil {
			continue
		}
		if math.Abs(a.Metres-d.Metres) > 1e-6 {
			t.Fatalf("A* %v, Dijkstra %v", a.Metres, d.Metres)
		}
		star, plain, found = star+a.Expanded, plain+d.Expanded, found+1
	}
	if found < 100 || star >= plain {
		t.Fatalf("%d routes, A* expanded %d, Dijkstra %d", found, star, plain)
	}
	t.Logf("%d routes: A* settled %d corners, Dijkstra %d", found, star, plain)
}

func TestHandler(t *testing.T) {
	handler := NewIndex(Generate(20, 20, 4)).Handler()
	for url, status := range map[string]int{
		"/": 200, "/api/map": 200, "/api/nearby?x=500&y=500&radius=300": 200,
		"/api/nearby?lat=52.005&lon=4.305&radius=300": 200, "/api/complete?q=c": 200,
		"/api/nearby?x=1&y=1&radius=NaN": 400, "/api/nearby?x=1&y=1&radius=1e9": 400,
		"/api/route?fromx=1": 400,
	} {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, url, nil))
		if response.Code != status {
			t.Errorf("%s: %d, want %d", url, response.Code, status)
		}
	}
}
