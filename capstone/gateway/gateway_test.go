package gateway

import (
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/limiter"
)

func TestLimitersAgree(t *testing.T) {
	now := time.Unix(0, 0)
	token := limiter.NewTokenBucket(2, 5, now)
	leaky := limiter.NewLeakyBucket(2, 5, now)
	for _, ms := range []int{0, 0, 0, 0, 0, 0, 250, 500, 500, 750, 9000, 9000, 9000, 9000, 9000, 9000} {
		at := now.Add(time.Duration(ms) * time.Millisecond)
		a, _ := token.Allow(at)
		b, _ := leaky.Allow(at)
		if a != b {
			t.Fatalf("at %dms: token %v, leaky %v", ms, a, b)
		}
	}
}

type cluster struct {
	gateways []*Gateway
	public   []*httptest.Server
	admin    []*http.Server
	hits     atomic.Int64
}

// start runs three gateways. A short gossip interval also means a short wait
// before a silent peer is given up on, so only the test of gossip uses one.
func start(t *testing.T, gossipEvery time.Duration) *cluster {
	c := &cluster{}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c.hits.Add(1)
		fmt.Fprint(w, "hello from "+r.URL.Path)
	}))
	t.Cleanup(upstream.Close)
	config := Config{Gateways: map[string]string{}, Routes: []Route{
		{Prefix: "/", Upstream: upstream.URL, Rate: 0.001, Burst: 10},
		{Prefix: "/cached/", Upstream: upstream.URL, Rate: 1000, Burst: 1000, CacheMs: 60_000},
	}}
	var listeners []net.Listener
	for i := range 3 {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		listeners = append(listeners, l)
		config.Gateways[fmt.Sprintf("g%d", i)] = l.Addr().String()
	}
	for i, l := range listeners {
		// A slow test machine must not make a gateway give up on the owner and
		// grant an extra request.
		g, err := New(fmt.Sprintf("g%d", i), config, Options{GossipEvery: gossipEvery, OwnerTimeout: 10 * time.Second})
		if err != nil {
			t.Fatal(err)
		}
		admin := &http.Server{Handler: g.AdminHandler()}
		go admin.Serve(l)
		public := httptest.NewServer(g)
		c.gateways, c.public, c.admin = append(c.gateways, g), append(c.public, public), append(c.admin, admin)
		t.Cleanup(func() {
			public.Close()
			admin.Close()
			g.Close()
		})
	}
	return c
}

func get(t *testing.T, url, key string) (*http.Response, string) {
	t.Helper()
	request, _ := http.NewRequest("GET", url, nil)
	if key != "" {
		request.Header.Set("X-API-Key", key)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, _ := io.ReadAll(response.Body)
	return response, string(body)
}

// A client spraying requests over three gateways still gets one allowance.
func TestLimitHoldsAcrossGateways(t *testing.T) {
	c := start(t, time.Hour)
	for _, client := range []string{"alice", "bob", "carol"} {
		allowed := 0
		for i := range 30 {
			response, _ := get(t, c.public[i%3].URL+"/x", client)
			if response.StatusCode == 200 {
				allowed++
			} else if response.Header.Get("Retry-After") == "" {
				t.Fatal("429 without Retry-After")
			}
		}
		if allowed != 10 {
			t.Fatalf("%s: %d allowed, want 10", client, allowed)
		}
	}
}

func TestSurvivesOwnerFailure(t *testing.T) {
	c := start(t, time.Hour)
	owner := c.gateways[0].ring.Shard("key:alice")
	var other string
	for i, g := range c.gateways {
		if g.id == owner {
			c.admin[i].Close()
		} else {
			other = c.public[i].URL
		}
	}
	if response, _ := get(t, other+"/x", "alice"); response.StatusCode != 200 {
		t.Fatalf("status %d with the owner down", response.StatusCode)
	}
}

func TestStatsSpreadByGossip(t *testing.T) {
	c := start(t, 20*time.Millisecond)
	for i := range 300 {
		get(t, c.public[i%3].URL+"/cached/a", fmt.Sprintf("user%d", i%50))
		get(t, c.public[i%3].URL+"/cached/a", "heavy")
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		done := true
		for _, g := range c.gateways {
			s := g.Stats()
			done = done && s.Allowed == 600 && math.Abs(float64(s.DistinctClients)-51) <= 2 &&
				len(s.TopClients) > 0 && s.TopClients[0] == (Client{"key:heavy", 300})
		}
		if done {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("did not converge: %+v", c.gateways[0].Stats())
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestCache(t *testing.T) {
	c := start(t, time.Hour)
	url := c.public[0].URL + "/cached/page"
	_, first := get(t, url, "")
	response, second := get(t, url, "")
	if first != second || response.Header.Get("X-Cache") != "hit" || c.hits.Load() != 1 {
		t.Fatalf("hits %d, X-Cache %q", c.hits.Load(), response.Header.Get("X-Cache"))
	}
	get(t, url, "alice") // requests with credentials bypass the shared cache
	if c.hits.Load() != 2 {
		t.Fatal("personal request answered from cache")
	}
}

// Sketches are large, so only a gateway's latest runs keep theirs.
func TestOldRunsAreDropped(t *testing.T) {
	all := newState()
	for i := range 10 {
		for _, id := range []string{"a", "b"} {
			one := newState()
			one.record(fmt.Sprintf("%s@%016x", id, i), "client", true)
			all.merge(one)
		}
	}
	if len(all.Sketches) != 2*keptRuns || all.Sketches["a@0000000000000009"] == nil {
		t.Errorf("%d sketches kept", len(all.Sketches))
	}
	if all.Allowed.Value() != 20 {
		t.Errorf("counted %d requests, want 20", all.Allowed.Value())
	}
}
