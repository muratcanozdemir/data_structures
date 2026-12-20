// Package search is a small web search engine: a polite crawler, an inverted
// index in an LSM tree, PageRank and a query page.
package search

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/bloom"
	"github.com/muratcanozdemir/data_structures/capstone/breaker"
	"github.com/muratcanozdemir/data_structures/capstone/gobs"
	"github.com/muratcanozdemir/data_structures/capstone/heap"
	"github.com/muratcanozdemir/data_structures/capstone/limiter"
	"github.com/muratcanozdemir/data_structures/capstone/lsm"
	"github.com/muratcanozdemir/data_structures/capstone/sketch"
	"github.com/muratcanozdemir/data_structures/capstone/telemetry"
)

// Agent is how the crawler names itself, in requests and in robots.txt.
const Agent = "data-structures-search"

const (
	maxBody   = 1 << 20
	maxURL    = 2_000
	pageKey   = "page/"
	aliasKey  = "alias/" // a redirect: the value is the target URL
	seenSize  = 200_000
	seenError = 0.001
)

// CrawlConfig bounds a crawl. Zero values select the defaults.
type CrawlConfig struct {
	Seeds    []string // the crawl never leaves the hosts of these
	MaxPages int      // pages requested, redirects and failures included
	MaxDepth int      // links followed from a seed
	Workers  int      // requests in flight, at most one per host
	Rate     float64  // requests per second to one host
	Burst    float64
	Client   *http.Client
	// A host whose pages fail BreakerFailures times in a row is left alone for
	// BreakerCooldown, then tried with one page. If that and one more such try
	// fail too, the crawl gives the host up.
	BreakerFailures int
	BreakerCooldown time.Duration
}

// CrawlStats counts what a crawl did.
type CrawlStats struct {
	Requested, Stored, Redirected, Failed, Disallowed int
	Abandoned                                         int    // pages of hosts given up on, never requested
	Discovered                                        uint64 // distinct URLs linked to, estimated
}

// Page is one crawled document.
type Page struct {
	URL, Title, Text string
	Links            []string
}

type target struct {
	url   *url.URL
	depth int
}

type host struct {
	name   string
	queue  []target
	bucket *limiter.TokenBucket
	rules  *robots // nil until robots.txt has been fetched
	busy   bool
	ready  time.Time

	breaker *breaker.Breaker
	call    *breaker.Call // the page request in flight
	failing int           // page requests in a row that found the host down
	gone    bool          // given up on
}

// probes is how many tries an open breaker gets before the host is given up.
const probes = 2

type result struct {
	host     *host
	target   target
	rules    *robots // set if this was robots.txt
	document *document
	redirect string
	err      error
	down     bool // the host is in trouble, not just the page
}

type crawler struct {
	config CrawlConfig
	db     *lsm.DB
	hosts  map[string]*host
	due    *heap.Heap[*host] // idle hosts with work, soonest first
	seen   *bloom.Filter
	urls   sketch.HyperLogLog
	stats  CrawlStats
}

// Crawl replaces the content of db with the pages reachable from the seeds. It
// goes breadth first within each host.
func Crawl(ctx context.Context, db *lsm.DB, config CrawlConfig) (_ CrawlStats, err error) {
	ctx, end := crawls.Trace(ctx)
	defer end(&err)
	set := func(v *int, d int) {
		if *v <= 0 {
			*v = d
		}
	}
	set(&config.MaxPages, 500)
	set(&config.MaxDepth, 10)
	set(&config.Workers, 8)
	if config.Rate <= 0 {
		config.Rate = 2
	}
	config.Burst = max(config.Burst, 1)
	set(&config.BreakerFailures, 3)
	if config.BreakerCooldown <= 0 {
		config.BreakerCooldown = 10 * time.Second
	}
	client := http.Client{Timeout: 10 * time.Second, Transport: telemetry.Transport(nil)}
	if config.Client != nil {
		client = *config.Client
	}
	// Redirects are links like any other: they must pass robots.txt and wait
	// their turn, so the client must not follow them itself.
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	config.Client = &client

	c := &crawler{
		config: config, db: db, hosts: map[string]*host{},
		due:  heap.New(func(a, b *host) bool { return a.ready.Before(b.ready) }),
		seen: bloom.New(seenSize, seenError), urls: sketch.NewHyperLogLog(),
	}
	var seeds []*url.URL
	for _, seed := range config.Seeds {
		u, err := normalize(nil, seed)
		if err != nil {
			return c.stats, fmt.Errorf("seed %q: %w", seed, err)
		}
		seeds = append(seeds, u)
		if c.hosts[u.Host] == nil {
			c.hosts[u.Host] = &host{name: u.Host, bucket: limiter.NewTokenBucket(config.Rate, config.Burst, time.Now()),
				breaker: breaker.New(config.BreakerFailures, config.BreakerCooldown)}
		}
	}
	if len(seeds) == 0 {
		return c.stats, errors.New("no seeds")
	}
	if err := db.Replace(nil); err != nil {
		return c.stats, err
	}
	for _, u := range seeds {
		c.discover(u, 0)
	}
	err = c.run(ctx)
	c.stats.Discovered = c.urls.Count()
	return c.stats, err
}

// normalize resolves a link and puts it in the one form used as its identity.
func normalize(base *url.URL, link string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(link))
	if err != nil {
		return nil, err
	}
	if base != nil {
		u = base.ResolveReference(u)
	}
	u.Scheme, u.Host = strings.ToLower(u.Scheme), strings.ToLower(u.Host)
	if u.Scheme != "http" && u.Scheme != "https" || u.Host == "" || u.User != nil {
		return nil, errors.New("not a web address")
	}
	if port := u.Port(); u.Scheme == "http" && port == "80" || u.Scheme == "https" && port == "443" {
		u.Host = strings.TrimSuffix(u.Host, ":"+port)
	}
	if u.Path == "" {
		u.Path = "/"
	}
	u.Fragment, u.RawFragment = "", ""
	if len(u.String()) > maxURL {
		return nil, errors.New("address too long")
	}
	return u, nil
}

// discover queues a URL if it is new and on one of the seed hosts.
func (c *crawler) discover(u *url.URL, depth int) {
	address := u.String()
	c.urls.Add(address)
	h := c.hosts[u.Host]
	if h == nil || depth > c.config.MaxDepth || !c.seen.Add(address) {
		return
	}
	if h.gone {
		c.stats.Abandoned++
		return
	}
	h.queue = append(h.queue, target{u, depth})
	if !h.busy && len(h.queue) == 1 {
		c.due.Push(h)
	}
}

// run dispatches requests until there is nothing left to do. Only this
// goroutine touches the crawler's state.
func (c *crawler) run(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	results := make(chan result, c.config.Workers)
	inFlight := 0
	var failure error
	fail := func(err error) {
		if failure == nil {
			failure = err
			cancel()
		}
	}
	for {
		var wake <-chan time.Time
		for failure == nil && ctx.Err() == nil && inFlight < c.config.Workers {
			h, ok := c.due.Pop()
			if !ok {
				break
			}
			now := time.Now()
			if h.ready.After(now) {
				c.due.Push(h)
				wake = time.After(h.ready.Sub(now))
				break
			}
			if c.start(ctx, h, now, results) {
				inFlight++
			}
		}
		if inFlight == 0 && wake == nil {
			break
		}
		select {
		case <-wake:
		case r := <-results:
			inFlight--
			if ctx.Err() == nil {
				if err := c.finish(r); err != nil {
					fail(err)
				}
			}
		case <-ctx.Done():
			for ; inFlight > 0; inFlight-- {
				<-results
			}
		}
	}
	if failure != nil {
		return failure
	}
	return ctx.Err()
}

// start sends the next request for an idle host, if one is allowed now.
func (c *crawler) start(ctx context.Context, h *host, now time.Time, results chan<- result) bool {
	if h.rules != nil { // drop what needs no request
		for len(h.queue) > 0 && !h.rules.allows(h.queue[0].url.RequestURI()) {
			h.queue = h.queue[1:]
			c.stats.Disallowed++
		}
		if len(h.queue) == 0 || c.stats.Requested >= c.config.MaxPages {
			return false
		}
	}
	// ANCHOR: breaker
	var call *breaker.Call
	if h.rules != nil {
		var retry time.Duration
		if call, retry = h.breaker.Allow(now); call == nil {
			h.ready = now.Add(retry)
			c.due.Push(h)
			return false
		}
	}
	// ANCHOR_END: breaker
	if ok, retry := h.bucket.Allow(now); !ok {
		if call != nil {
			call.Drop()
		}
		h.ready = now.Add(retry)
		c.due.Push(h)
		return false
	}
	h.call = call
	h.busy = true
	next := h.queue[0]
	if h.rules == nil {
		u := &url.URL{Scheme: next.url.Scheme, Host: h.name, Path: "/robots.txt"}
		go func() {
			rules := c.fetchRobots(ctx, u.String())
			results <- result{host: h, rules: &rules}
		}()
		return true
	}
	h.queue = h.queue[1:]
	c.stats.Requested++
	go func() { results <- c.fetch(ctx, h, next) }()
	return true
}

func (c *crawler) finish(r result) error {
	h := r.host
	defer func() {
		h.busy = false
		if len(h.queue) > 0 {
			c.due.Push(h)
		}
	}()
	if r.rules == nil {
		c.judge(h, r.down)
	}
	switch {
	case r.rules != nil:
		h.rules = r.rules
		if delay := r.rules.delay; delay > 0 && 1/delay.Seconds() < c.config.Rate {
			h.bucket = limiter.NewTokenBucket(1/delay.Seconds(), 1, time.Now())
			h.bucket.Allow(time.Now()) // the robots.txt request counts
		}
	case r.err != nil:
		c.stats.Failed++
	case r.redirect != "":
		to, err := normalize(r.target.url, r.redirect)
		if err != nil {
			c.stats.Failed++
			return nil
		}
		c.stats.Redirected++
		c.discover(to, r.target.depth)
		return c.db.Write(lsm.Op{Key: aliasKey + r.target.url.String(), Value: []byte(to.String())})
	default:
		base := r.target.url
		if r.document.Base != "" {
			if u, err := normalize(base, r.document.Base); err == nil {
				base = u
			}
		}
		page := Page{URL: r.target.url.String(), Title: r.document.Title, Text: r.document.Text}
		if !r.document.NoLinks {
			for _, link := range r.document.Links {
				if u, err := normalize(base, link); err == nil {
					page.Links = append(page.Links, u.String())
					c.discover(u, r.target.depth+1)
				}
			}
		}
		if r.document.NoIndex {
			return nil
		}
		buffer, err := gobs.Encode(page)
		if err != nil {
			return err
		}
		c.stats.Stored++
		return c.db.Write(lsm.Op{Key: pageKey + page.URL, Value: buffer})
	}
	return nil
}

// judge tells the host's breaker how a page request went, and gives the host up
// if it stays down.
func (c *crawler) judge(h *host, down bool) {
	if !down {
		h.failing = 0
		h.call.Success()
		return
	}
	h.call.Failure(time.Now())
	if h.failing++; h.failing < c.config.BreakerFailures+probes {
		return
	}
	c.stats.Abandoned += len(h.queue)
	h.queue, h.gone = nil, true
}

func (c *crawler) get(ctx context.Context, address string) (*http.Response, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("User-Agent", Agent)
	return c.config.Client.Do(request)
}

// fetchRobots treats a missing file as no rules, and a server that cannot say
// as forbidding everything.
func (c *crawler) fetchRobots(ctx context.Context, address string) robots {
	response, err := c.get(ctx, address)
	if err != nil {
		return disallowAll
	}
	defer response.Body.Close()
	switch {
	case response.StatusCode >= 500 || response.StatusCode == http.StatusTooManyRequests:
		return disallowAll
	case response.StatusCode != http.StatusOK:
		return robots{}
	}
	text, err := io.ReadAll(io.LimitReader(response.Body, maxBody))
	if err != nil {
		return disallowAll
	}
	return parseRobots(string(text), Agent)
}

func (c *crawler) fetch(ctx context.Context, h *host, t target) result {
	ctx, end := fetches.Within(ctx)
	defer end(nil)
	out := result{host: h, target: t}
	response, err := c.get(ctx, t.url.String())
	if err != nil {
		out.err, out.down = err, true
		return out
	}
	defer response.Body.Close()
	switch response.StatusCode {
	case http.StatusTooManyRequests, http.StatusBadGateway,
		http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		out.down = true
	}
	if code := response.StatusCode; code >= 300 && code < 400 {
		out.redirect = response.Header.Get("Location")
		if out.redirect == "" {
			out.err = fmt.Errorf("status %d without a location", code)
		}
		return out
	}
	kind, _, _ := mime.ParseMediaType(response.Header.Get("Content-Type"))
	if response.StatusCode != http.StatusOK || kind != "text/html" {
		out.err = fmt.Errorf("status %d, type %q", response.StatusCode, kind)
		return out
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, maxBody))
	if err != nil {
		out.err, out.down = err, true
		return out
	}
	document := parseHTML(strings.ToValidUTF8(string(body), "�"))
	out.document = &document
	return out
}
