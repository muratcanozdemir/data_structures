// Package gateway is a reverse proxy with rate limits that hold across several
// instances. Consistent hashing gives each client one owning gateway, which
// keeps that client's bucket; the others ask it. Responses are cached in an LRU,
// and gateways gossip mergeable statistics to each other. Each route has its own
// upstream timeout, limit on requests in flight and circuit breaker, so that a
// slow or failing upstream does not take the other routes with it.
//
// The admin handler has no authentication: expose it only to other gateways.
package gateway

import (
	"bytes"
	"cmp"
	"context"
	"encoding/gob"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"log"
	"maps"
	"math"
	"math/rand/v2"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/breaker"
	"github.com/muratcanozdemir/data_structures/capstone/gossip"
	"github.com/muratcanozdemir/data_structures/capstone/limiter"
	"github.com/muratcanozdemir/data_structures/capstone/lru"
	"github.com/muratcanozdemir/data_structures/capstone/ring"
	"github.com/muratcanozdemir/data_structures/capstone/telemetry"
)

const maxCached = 1 << 20 // bytes per response

// What a route gets for the settings it leaves at zero.
const (
	defaultTimeoutMs   = 10_000
	defaultMaxInFlight = 100
	defaultBreakAfter  = 5
	defaultCooldownMs  = 5_000
)

// Route forwards requests under Prefix to Upstream. The longest prefix wins.
type Route struct {
	Prefix    string  `json:"prefix"`
	Upstream  string  `json:"upstream"`
	Algorithm string  `json:"algorithm"` // "token" (default) or "leaky"
	Rate      float64 `json:"rate"`      // requests a second per client
	Burst     float64 `json:"burst"`
	CacheMs   int     `json:"cache_ms"` // 0 disables caching
	// The rest protect the gateway from the upstream, each gateway for itself.
	// Zero selects the default.
	TimeoutMs   int `json:"timeout_ms"`    // longest wait while the upstream says nothing
	MaxInFlight int `json:"max_in_flight"` // requests at the upstream at once
	BreakAfter  int `json:"break_after"`   // failures in a row that open the breaker
	CooldownMs  int `json:"cooldown_ms"`   // how long it stays open before a probe
}

// Config is the same for every gateway.
type Config struct {
	Gateways map[string]string `json:"gateways"` // ID -> admin host:port
	Routes   []Route           `json:"routes"`
}

// Options tune the gateway. Zero values select the defaults.
type Options struct {
	GossipEvery time.Duration
	Now         func() time.Time
	// OwnerTimeout is how long to wait for the instance that owns a client
	// before deciding locally.
	OwnerTimeout time.Duration
	// The rest let a test run gateways on a simulated network.
	Transport http.RoundTripper // to other gateways; nil means the usual one
	Upstream  http.RoundTripper // to upstreams, likewise
	Seed      uint64            // makes the choice of peers repeatable
}

type cached struct {
	header  http.Header
	body    []byte
	expires time.Time
}

type decision struct {
	OK    bool
	Retry time.Duration
}

// Gateway is one instance.
type Gateway struct {
	id string
	// run is what this run of the gateway counts under. Counts start at zero,
	// so under the ID alone, merging would hide them behind the larger ones
	// that the others remember from before a restart.
	run      string
	config   Config
	now      func() time.Time
	ring     ring.Ring
	detector *gossip.Detector
	client   *http.Client
	proxies  []*httputil.ReverseProxy // by route
	slots    []chan struct{}          // by route, one place for each request in flight
	breakers []*breaker.Breaker       // by route

	mu      sync.Mutex
	buckets *lru.Cache[string, limiter.Limiter]
	cache   *lru.Cache[string, cached]
	state   State

	stop    context.CancelFunc
	done    context.Context
	workers sync.WaitGroup
}

// New validates the config and starts gossiping.
func New(id string, config Config, options Options) (*Gateway, error) {
	if _, ok := config.Gateways[id]; !ok {
		return nil, fmt.Errorf("gateway %q is not in the config", id)
	}
	if options.GossipEvery == 0 {
		options.GossipEvery = time.Second
	}
	if options.Now == nil {
		options.Now = time.Now
	}
	if options.OwnerTimeout == 0 {
		options.OwnerTimeout = 250 * time.Millisecond
	}
	names := slices.Sorted(maps.Keys(config.Gateways))
	peers := slices.DeleteFunc(slices.Clone(names), func(n string) bool { return n == id })
	g := &Gateway{
		id: id, config: config, now: options.Now,
		ring:     ring.New(names, 100),
		detector: gossip.New(id, peers, 5*options.GossipEvery),
		client:   &http.Client{Timeout: options.OwnerTimeout, Transport: telemetry.Transport(options.Transport)},
		buckets:  lru.New[string, limiter.Limiter](100_000),
		cache:    lru.New[string, cached](1_000),
		state:    newState(),
		run:      fmt.Sprintf("%s@%016x", id, options.Now().UnixNano()),
	}
	// Longest prefix first, so that the first match is the most specific.
	g.config.Routes = slices.Clone(config.Routes)
	slices.SortStableFunc(g.config.Routes, func(a, b Route) int { return len(b.Prefix) - len(a.Prefix) })
	for i, route := range g.config.Routes {
		upstream, err := url.Parse(route.Upstream)
		if err != nil || upstream.Host == "" {
			return nil, fmt.Errorf("route %q: bad upstream %q", route.Prefix, route.Upstream)
		}
		if route.Rate <= 0 || route.Burst < 1 {
			return nil, fmt.Errorf("route %q: need rate > 0 and burst >= 1", route.Prefix)
		}
		if route.Algorithm != "" && route.Algorithm != "token" && route.Algorithm != "leaky" {
			return nil, fmt.Errorf("route %q: unknown algorithm %q", route.Prefix, route.Algorithm)
		}
		if route.TimeoutMs < 0 || route.MaxInFlight < 0 || route.BreakAfter < 0 || route.CooldownMs < 0 {
			return nil, fmt.Errorf("route %q: timeout, limits and cooldown cannot be negative", route.Prefix)
		}
		timeout := time.Duration(cmp.Or(route.TimeoutMs, defaultTimeoutMs)) * time.Millisecond
		cooldown := time.Duration(cmp.Or(route.CooldownMs, defaultCooldownMs)) * time.Millisecond
		g.slots = append(g.slots, make(chan struct{}, cmp.Or(route.MaxInFlight, defaultMaxInFlight)))
		g.breakers = append(g.breakers, breaker.New(cmp.Or(route.BreakAfter, defaultBreakAfter), cooldown))
		next := options.Upstream
		if next == nil {
			next = http.DefaultTransport
		}
		proxy := &httputil.ReverseProxy{
			Transport: guard{telemetry.Transport(next), timeout, g.now},
			Rewrite: func(r *httputil.ProxyRequest) {
				r.SetURL(upstream)
				r.SetXForwarded()
			},
			ErrorHandler: upstreamError,
		}
		if route.CacheMs > 0 {
			proxy.ModifyResponse = g.keep(i, time.Duration(route.CacheMs)*time.Millisecond)
		}
		g.proxies = append(g.proxies, proxy)
	}
	if options.Seed != 0 {
		own := fnv.New64a()
		own.Write([]byte(id))
		g.detector.Rand = rand.New(rand.NewPCG(options.Seed, own.Sum64()))
	}
	g.done, g.stop = context.WithCancel(context.Background())
	g.workers.Go(func() {
		ticker := time.NewTicker(options.GossipEvery)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				g.gossipOnce()
			case <-g.done.Done():
				return
			}
		}
	})
	return g, nil
}

// Close stops gossiping.
func (g *Gateway) Close() {
	g.stop()
	g.workers.Wait()
}

// clientID prefers an API key. The key is not verified here, so a client can
// invent new ones: check keys before relying on these limits against abuse.
func clientID(r *http.Request) string {
	if key := r.Header.Get("X-API-Key"); key != "" && len(key) <= 128 {
		return "key:" + key
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	return "ip:" + host
}

// shareable requests carry nothing that could make the response personal.
func shareable(r *http.Request) bool {
	return r.Method == http.MethodGet && r.Header.Get("Authorization") == "" &&
		r.Header.Get("Cookie") == "" && r.Header.Get("X-API-Key") == "" && r.Header.Get("Range") == ""
}

type cacheKey struct{}

// keep returns a hook that stores a response if it is safe to share.
func (g *Gateway) keep(route int, ttl time.Duration) func(*http.Response) error {
	return func(response *http.Response) error {
		key, ok := response.Request.Context().Value(cacheKey{}).(string)
		control := strings.ToLower(response.Header.Get("Cache-Control"))
		if !ok || response.StatusCode != http.StatusOK || response.ContentLength < 0 ||
			response.ContentLength > maxCached || response.Header.Get("Set-Cookie") != "" ||
			response.Header.Get("Vary") != "" || strings.Contains(control, "no-store") ||
			strings.Contains(control, "no-cache") || strings.Contains(control, "private") {
			return nil
		}
		body, err := io.ReadAll(response.Body)
		if err != nil {
			return err
		}
		response.Body = io.NopCloser(bytes.NewReader(body))
		g.mu.Lock()
		defer g.mu.Unlock()
		g.cache.Put(key, cached{response.Header.Clone(), body, g.now().Add(ttl)})
		return nil
	}
}

// ServeHTTP limits, answers from cache if it can, and otherwise proxies.
func (g *Gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	index := slices.IndexFunc(g.config.Routes, func(route Route) bool {
		return strings.HasPrefix(r.URL.Path, route.Prefix)
	})
	if index < 0 {
		http.NotFound(w, r)
		return
	}
	client := clientID(r)
	d := g.limit(index, client)
	g.mu.Lock()
	g.state.record(g.run, client, d.OK)
	g.mu.Unlock()
	if !d.OK {
		limited.Inc()
		retryAfter(w, d.Retry)
		http.Error(w, "rate limit exceeded", http.StatusTooManyRequests)
		return
	}
	if g.config.Routes[index].CacheMs > 0 && shareable(r) {
		key := strconv.Itoa(index) + " " + r.Host + " " + r.URL.RequestURI()
		g.mu.Lock()
		hit, ok := g.cache.Get(key)
		g.mu.Unlock()
		if ok && g.now().Before(hit.expires) {
			maps.Copy(w.Header(), hit.header)
			cacheOf.Inc("hit")
			w.Header().Set("X-Cache", "hit")
			w.Write(hit.body)
			return
		}
		cacheOf.Inc("miss")
		r = r.WithContext(context.WithValue(r.Context(), cacheKey{}, key))
	}
	g.forward(index, w, r)
}

// forward proxies to the route's upstream, unless the route already has all the
// requests there that it may, or its breaker is open. Neither refusal waits.
func (g *Gateway) forward(route int, w http.ResponseWriter, r *http.Request) {
	select {
	case g.slots[route] <- struct{}{}:
		defer func() { <-g.slots[route] }()
	default:
		refused.Inc("in flight")
		unavailable(w, "too many requests in flight", 0)
		return
	}
	call, retry := g.breakers[route].Allow(g.now())
	if call == nil {
		refused.Inc("breaker open")
		unavailable(w, "upstream is failing", retry)
		return
	}
	defer call.Drop() // for a request that ended without saying how it went
	g.proxies[route].ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), callKey{}, call)))
}

func unavailable(w http.ResponseWriter, why string, retry time.Duration) {
	retryAfter(w, max(retry, time.Second))
	http.Error(w, why, http.StatusServiceUnavailable)
}

func retryAfter(w http.ResponseWriter, wait time.Duration) {
	w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(wait.Seconds()))))
}

func upstreamError(w http.ResponseWriter, _ *http.Request, err error) {
	log.Printf("gateway: upstream: %v", err)
	if errors.Is(err, errSilent) {
		w.WriteHeader(http.StatusGatewayTimeout)
		return
	}
	w.WriteHeader(http.StatusBadGateway)
}

// limit asks the client's owner. If the owner cannot be reached it decides
// locally: the service stays up, and during that time a client can get up to
// one allowance from each side of the failure.
func (g *Gateway) limit(route int, client string) decision {
	owner := g.ring.Shard(client)
	if owner != g.id && g.detector.Alive(owner) {
		if d, err := g.ask(owner, route, client); err == nil {
			return d
		}
	}
	return g.take(route, client)
}

// take uses this gateway's own bucket for the client.
func (g *Gateway) take(route int, client string) decision {
	r := g.config.Routes[route]
	key := r.Prefix + " " + client
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.now()
	bucket, ok := g.buckets.Get(key)
	if !ok {
		if r.Algorithm == "leaky" {
			bucket = limiter.NewLeakyBucket(r.Rate, r.Burst, now)
		} else {
			bucket = limiter.NewTokenBucket(r.Rate, r.Burst, now)
		}
		g.buckets.Put(key, bucket)
	}
	allowed, retry := bucket.Allow(now)
	return decision{allowed, retry}
}

type allowRequest struct {
	Route  string
	Client string
}

type gossipMessage struct {
	From  string
	Beats gossip.Heartbeats
	State State
}

// Stats is the cluster-wide view as this gateway last heard it.
type Stats struct {
	Allowed         uint64   `json:"allowed"`
	Limited         uint64   `json:"limited"`
	DistinctClients uint64   `json:"distinct_clients"`
	TopClients      []Client `json:"top_clients"`
}

// Stats returns the current view.
func (g *Gateway) Stats() Stats {
	g.mu.Lock()
	defer g.mu.Unlock()
	return Stats{g.state.Allowed.Value(), g.state.Limited.Value(), g.state.Clients.Count(), g.state.top(10)}
}

// AdminHandler serves statistics and the calls between gateways.
func (g *Gateway) AdminHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /stats", func(w http.ResponseWriter, _ *http.Request) {
		json.NewEncoder(w).Encode(g.Stats())
	})
	mux.HandleFunc("POST /internal/allow", func(w http.ResponseWriter, r *http.Request) {
		var in allowRequest
		if err := gob.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&in); err != nil {
			http.Error(w, "bad message", http.StatusBadRequest)
			return
		}
		route := slices.IndexFunc(g.config.Routes, func(route Route) bool { return route.Prefix == in.Route })
		if route < 0 {
			http.Error(w, "unknown route", http.StatusBadRequest)
			return
		}
		gob.NewEncoder(w).Encode(g.take(route, in.Client))
	})
	mux.HandleFunc("POST /internal/gossip", func(w http.ResponseWriter, r *http.Request) {
		var in gossipMessage
		if err := gob.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<20)).Decode(&in); err != nil {
			http.Error(w, "bad message", http.StatusBadRequest)
			return
		}
		beats := g.detector.Merge(in.Beats)
		g.mu.Lock()
		g.state.merge(in.State)
		reply := gossipMessage{g.id, beats, g.state.clone()}
		g.mu.Unlock()
		gob.NewEncoder(w).Encode(reply)
	})
	return mux
}

func (g *Gateway) post(to, path string, in, out any) error {
	var body bytes.Buffer
	if err := gob.NewEncoder(&body).Encode(in); err != nil {
		return err
	}
	request, err := http.NewRequestWithContext(g.done, http.MethodPost,
		"http://"+g.config.Gateways[to]+path, &body)
	if err != nil {
		return err
	}
	response, err := g.client.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return errors.New(response.Status)
	}
	return gob.NewDecoder(io.LimitReader(response.Body, 8<<20)).Decode(out)
}

func (g *Gateway) ask(owner string, route int, client string) (d decision, err error) {
	return d, g.post(owner, "/internal/allow", allowRequest{g.config.Routes[route].Prefix, client}, &d)
}

func (g *Gateway) gossipOnce() {
	to, beats := g.detector.Beat()
	if to == "" {
		return
	}
	g.mu.Lock()
	message := gossipMessage{g.id, beats, g.state.clone()}
	g.mu.Unlock()
	var reply gossipMessage
	if g.post(to, "/internal/gossip", message, &reply) != nil {
		return
	}
	g.detector.Merge(reply.Beats)
	g.mu.Lock()
	defer g.mu.Unlock()
	g.state.merge(reply.State)
}
