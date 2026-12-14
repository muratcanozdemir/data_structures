package lab

import (
	"cmp"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/gateway"
)

// The gateway promises that a client gets one allowance however it spreads its
// requests, and no more than one from each gateway while they cannot reach each
// other; that a cached answer is no older than its route allows; and that the
// statistics every gateway reports come to count each request once.

const (
	rate, burst = 2, 3
	cacheTicks  = 20
)

// served is one request that was let through.
type served struct{ sent, got int }

type proxies struct {
	s        *sim
	gateways map[string]*gateway.Gateway
	starts   int // buckets that may ever have existed for one client
	allowed  map[string][]served
	wrong    string
	// What the statistics said when everything had been mended, and how many
	// requests have been answered since.
	before   uint64
	answered int
	mended   bool
}

type upstream struct{ s *sim }

// RoundTrip answers with the tick at which it was asked.
func (u upstream) RoundTrip(r *http.Request) (*http.Response, error) {
	// Not u.s.now, which the simulator may be changing as a timer brings us here.
	body := strconv.Itoa(int(time.Since(u.s.began) / tick))
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, ContentLength: int64(len(body)),
		Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
}

func (p *proxies) start(s *sim, id string) node {
	if p.s != s { // a new run
		*p = proxies{s: s, gateways: map[string]*gateway.Gateway{}, allowed: map[string][]served{}}
	}
	p.starts++
	config := gateway.Config{Gateways: s.addresses(), Routes: []gateway.Route{
		{Prefix: "/", Upstream: "http://up.lab", Rate: rate, Burst: burst},
		{Prefix: "/cached/", Upstream: "http://up.lab", Rate: 1000, Burst: 1000,
			CacheMs: int(cacheTicks * tick / time.Millisecond)},
	}}
	clock := s.clock(id)
	g, err := gateway.New(id, config, gateway.Options{Transport: s.transport(id), Upstream: upstream{s},
		Seed: s.seed + 1, Now: func() time.Time { return time.Unix(0, 0).Add(clock()) },
		// Off the beat of the other timers, so that they do not race.
		GossipEvery: 5*tick + 3*tick/20, OwnerTimeout: 25*tick + tick/4})
	if err != nil {
		s.t.Fatal(err)
	}
	p.gateways[id] = g
	admin := g.AdminHandler()
	return node{
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(r.URL.Path, "/internal/") {
				admin.ServeHTTP(w, r)
				return
			}
			g.ServeHTTP(w, r)
		}),
		func() error { g.Close(); return nil },
	}
}

func (p *proxies) total() uint64 {
	stats := p.gateways[p.s.ids[0]].Stats()
	return stats.Allowed + stats.Limited
}

// ask sends a request as the named client, or as nobody for a page that all may
// share.
func (p *proxies) ask(client, path string) request {
	sent := p.s.now
	header := http.Header{}
	if client != "" {
		header.Set("X-API-Key", client)
	}
	return request{key: "page", model: anything, input: Write{path}, method: http.MethodGet, path: path,
		header: header,
		answer: func(status int, body string) (any, outcome) {
			if status != http.StatusOK && status != http.StatusTooManyRequests {
				return nil, didNotHappen
			}
			if p.mended {
				if p.answered++; p.answered == lastRequests {
					clear(p.s.cut)
					p.s.note("heal")
				}
			}
			switch {
			case client != "" && status == http.StatusOK:
				p.allowed[client] = append(p.allowed[client], served{sent, p.s.now})
			case client == "" && status == http.StatusOK:
				made, err := strconv.Atoi(body)
				if err != nil || made < sent-cacheTicks {
					p.wrong = cmp.Or(p.wrong, fmt.Sprintf("%s: asked at tick %d, answered with a page of tick %s",
						path, sent, body))
				}
			}
			return nil, happened
		}}
}

func (p *proxies) next(s *sim, c int) request {
	if s.rng.IntN(4) == 0 {
		return p.ask("", fmt.Sprint("/cached/", s.rng.IntN(3)))
	}
	// Two names between four, so that one asks faster than it is allowed.
	return p.ask(fmt.Sprint("u", c%2), "/x")
}

// overspent looks for a stretch of time in which a client was let through more
// often than the given number of buckets allow.
func (p *proxies) overspent(buckets int) string {
	for _, client := range slices.Sorted(maps.Keys(p.allowed)) {
		all := p.allowed[client]
		for _, from := range all {
			for _, to := range all {
				count := 0
				for _, r := range all {
					if r.sent >= from.sent && r.got <= to.got {
						count++
					}
				}
				span := time.Duration(to.got-from.sent) * tick
				if limit := float64(buckets) * (burst + rate*span.Seconds()); span >= 0 && float64(count) > limit {
					return fmt.Sprintf("%s was let through %d times between ticks %d and %d, more than %d buckets allow",
						client, count, from.sent, to.got, buckets)
				}
			}
		}
	}
	return ""
}

// lastRequests are made once all is mended, to see that they are counted.
const lastRequests = 12

// restartAlone restarts one gateway where it cannot hear what the others
// remember of it, until the last requests have been answered.
func (p *proxies) restartAlone() {
	s := p.s
	id := s.ids[s.rng.IntN(len(s.ids))]
	for _, other := range s.ids {
		if other != id {
			s.cut[[2]string{id, other}], s.cut[[2]string{other, id}] = true, true
		}
	}
	s.note("restart %s, cut off", id)
	s.stop(id)
	s.start(id)
}

func proxySystem(name string, restart bool, buckets func(p *proxies) int) system {
	p := &proxies{}
	return system{
		name:  name,
		calls: func(path string) bool { return strings.HasPrefix(path, "/internal/") },
		start: p.start,
		next:  p.next,
		final: func(*sim) []request {
			p.before, p.mended = p.total(), true
			if restart {
				p.restartAlone()
			}
			var out []request
			for i := range lastRequests {
				out = append(out, p.ask(fmt.Sprint("u", i%2), "/x"))
			}
			return out
		},
		check: func(s *sim) string { return cmp.Or(p.wrong, p.overspent(buckets(p))) },
		settled: func(s *sim) string {
			want := p.before + uint64(p.answered)
			for _, id := range s.ids {
				stats := p.gateways[id].Stats()
				if got := stats.Allowed + stats.Limited; got != want {
					return fmt.Sprintf("%s counts %d requests; it was %d once mended, and %d were answered since",
						id, got, p.before, p.answered)
				}
			}
			return ""
		},
	}
}

func gatewaySystem() system {
	return proxySystem("gateway", true, func(p *proxies) int { return p.starts })
}

// healthyGatewaySystem has no faults, so there is only ever one bucket.
func healthyGatewaySystem() system {
	sys := proxySystem("healthy gateway", false, func(*proxies) int { return 1 })
	sys.punctual, sys.fault = true, func(*sim) {}
	return sys
}

func TestGateway(t *testing.T) {
	t.Parallel()
	run(t, gatewaySystem())
}

func TestHealthyGateway(t *testing.T) {
	t.Parallel()
	run(t, healthyGatewaySystem())
}
