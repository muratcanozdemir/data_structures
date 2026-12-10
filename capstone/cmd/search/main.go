// Command search crawls a set of sites, indexes them and serves a search page.
// Without -seeds it makes its own three sites and crawls those.
package main

import (
	"context"
	"flag"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/muratcanozdemir/data_structures/capstone/lsm"
	"github.com/muratcanozdemir/data_structures/capstone/search"
	"github.com/muratcanozdemir/data_structures/capstone/serve"
)

func main() {
	listen := flag.String("listen", "127.0.0.1:8100", "address to serve the search page on")
	seeds := flag.String("seeds", "", "comma-separated URLs to crawl; the crawl stays on their hosts")
	demoPort := flag.Int("demo-port", 8101, "first of three local ports for the demo sites")
	data := flag.String("data", "data/search", "directory for crawled pages and the index")
	maxPages := flag.Int("max", 500, "most pages to request")
	rate := flag.Float64("rate", 0, "requests per second to one host (default 1, or 50 for the demo)")
	crawl := flag.Bool("crawl", true, "crawl and rebuild the index; false serves the stored one")
	flag.Parse()

	if err := run(*listen, *seeds, *data, *demoPort, *maxPages, *rate, *crawl); err != nil {
		log.Fatal(err)
	}
}

func run(listen, seeds, data string, demoPort, maxPages int, rate float64, crawl bool) error {
	config := search.CrawlConfig{MaxPages: maxPages, Rate: rate, Burst: 1}
	if seeds != "" {
		config.Seeds = strings.Split(seeds, ",")
		if rate <= 0 {
			config.Rate = 1
		}
	} else {
		if rate <= 0 {
			config.Rate = 50
		}
		// The demo sites stay up so that the result links work.
		var listeners [3]net.Listener
		var bases [3]string
		for i := range listeners {
			var err error
			listeners[i], err = net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(demoPort+i)))
			if err != nil {
				return err
			}
			bases[i] = "http://" + listeners[i].Addr().String()
		}
		for i, site := range search.DemoSites(bases) {
			go func() { log.Fatal(http.Serve(listeners[i], site)) }()
		}
		config.Seeds = []string{bases[0] + "/", bases[1] + "/", bases[2] + "/"}
	}

	pages, err := lsm.Open(filepath.Join(data, "pages"), lsm.Options{})
	if err != nil {
		return err
	}
	defer pages.Close()
	store, err := lsm.Open(filepath.Join(data, "index"), lsm.Options{})
	if err != nil {
		return err
	}
	defer store.Close()

	if crawl {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		stats, err := search.Crawl(ctx, pages, config)
		stop()
		if err != nil {
			return err
		}
		log.Printf("crawl: %d requested, %d stored, %d redirected, %d failed, %d disallowed, about %d addresses seen",
			stats.Requested, stats.Stored, stats.Redirected, stats.Failed, stats.Disallowed, stats.Discovered)
		if err := search.Build(pages, store); err != nil {
			return err
		}
	}
	index, err := search.Open(store)
	if err != nil {
		return err
	}
	return serve.Run(map[string]http.Handler{listen: index.Handler()})
}
