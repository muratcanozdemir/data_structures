package search

import (
	"fmt"
	"net/http"
	"strings"
)

// The demo is three small sites about the topics of this book, with the things
// a crawler has to cope with: a redirect, a copy, a dead link and a page that
// robots.txt keeps it out of.

type article struct {
	site        int
	slug, title string
	related     string // slugs, space separated
	text        string
}

var siteNames = [3]string{"Structures", "Storage", "Distributed systems"}

var articles = []article{
	{0, "heap", "Binary heap", "skiplist graph",
		"A binary heap keeps the smallest item at the root of a tree stored in an array. Push and pop take logarithmic time, which suits priority queues and shortest path searches."},
	{0, "trie", "Trie", "heap",
		"A trie stores strings by their letters, one level per letter, so every string with a given prefix sits under one node. Search boxes use it to complete what you type."},
	{0, "bloom", "Bloom filter", "hyperloglog lsm",
		"A Bloom filter is a set in a few bits per item. It may say it holds an item it never saw, but never forgets one it did. A web crawler can use it to remember which addresses it has seen."},
	{0, "hyperloglog", "HyperLogLog", "bloom",
		"HyperLogLog estimates how many distinct items a stream held using a few kilobytes of memory, however long the stream."},
	{0, "skiplist", "Skip list", "heap lsm",
		"A skip list is a sorted linked list with extra express lanes chosen at random. It gives logarithmic search without any rebalancing."},
	{0, "graph", "Graph algorithms", "heap pagerank",
		"Breadth first search explores a graph level by level. Dijkstra and A star find shortest paths using a priority queue."},
	{0, "pagerank", "PageRank", "graph",
		"PageRank scores a page by the pages that link to it. A link from an important page counts for more than a link from an obscure one."},
	{1, "wal", "Write-ahead log", "lsm btree",
		"A write ahead log records each change on disk before applying it. After a crash the log is replayed, so an acknowledged write is never lost."},
	{1, "lsm", "Log-structured merge tree", "wal bloom btree",
		"An LSM tree collects writes in memory and flushes them to sorted files that are never modified. Compaction merges the files. A Bloom filter lets a read skip files that cannot hold the key. A write ahead log protects the writes still in memory."},
	{1, "btree", "B+ tree", "lsm wal",
		"A B+ tree keeps keys sorted in wide pages, with every value in a leaf and the leaves linked for range scans. Databases use it as their default index."},
	{1, "inverted", "Inverted index", "trie lsm pagerank",
		"An inverted index maps each word to the documents that contain it. A search engine intersects those lists and ranks the matching documents."},
	{2, "raft", "Raft", "paxos wal lock",
		"Raft is a consensus algorithm. A leader is elected for a term and replicates a log to its followers. An entry is committed once a majority has stored it."},
	{2, "paxos", "Paxos", "raft",
		"Paxos is the classic consensus algorithm: proposers gather promises from a majority of acceptors before any value can be chosen."},
	{2, "hashing", "Consistent hashing", "gossip",
		"Consistent hashing places servers and keys on a ring, so adding a server moves only a small share of the keys."},
	{2, "gossip", "Gossip", "hashing vclock",
		"In a gossip protocol each node regularly tells a random peer what it knows, so news reaches the whole cluster in logarithmically many rounds."},
	{2, "vclock", "Vector clocks", "gossip",
		"A vector clock counts the events each node has seen. Comparing two clocks shows whether one change happened before another or the two were concurrent."},
	{2, "lock", "Distributed locks", "raft paxos",
		"A lease is a lock that expires. Because a paused client can outlive its lease, storage checks a fencing token that only ever increases. Consensus keeps the lock service consistent."},
	{2, "bucket", "Token bucket", "hashing",
		"A token bucket limits a rate while allowing bursts: tokens drip in at a steady rate and each request takes one. A polite web crawler keeps one bucket per host."},
}

// DemoSites returns a handler for each of the three sites, to be served at the
// given base URLs, such as "http://127.0.0.1:8101".
func DemoSites(bases [3]string) [3]http.Handler {
	address := map[string]string{}
	for _, a := range articles {
		address[a.slug] = bases[a.site] + "/" + a.slug
	}
	var out [3]http.Handler
	for site := range out {
		pages := map[string]string{}
		var index strings.Builder
		for _, a := range articles {
			if a.site != site {
				continue
			}
			var related strings.Builder
			for slug := range strings.FieldsSeq(a.related) {
				fmt.Fprintf(&related, `<li><a href="%s">%s</a></li>`, address[slug], slug)
			}
			fmt.Fprintf(&index, `<li><a href="/%s">%s</a></li>`, a.slug, a.title)
			body := fmt.Sprintf(`<h1>%s</h1><p>%s</p><p>See also:</p><ul>%s</ul><a href="/">%s</a>`,
				a.title, a.text, related.String(), siteNames[site])
			pages["/"+a.slug] = demoPage(a.title, body)
			if a.slug == "raft" { // the same page under a second address
				pages["/print/raft"] = pages["/raft"]
				fmt.Fprint(&index, `<li><a href="/print/raft">Raft, to print</a></li><li><a href="/consensus">Consensus</a></li>`)
			}
		}
		var others strings.Builder
		for other, base := range bases {
			if other != site {
				fmt.Fprintf(&others, `<li><a href="%s/">%s</a></li>`, base, siteNames[other])
			}
		}
		pages["/"] = demoPage(siteNames[site], fmt.Sprintf(
			`<h1>%s</h1><ul>%s</ul><p>Elsewhere:</p><ul>%s</ul>`+
				`<a href="/private/notes">notes</a> <a href="/missing">missing</a>`,
			siteNames[site], index.String(), others.String()))
		pages["/private/notes"] = demoPage("Private notes", "A crawler that obeys robots.txt never reads this.")

		out[site] = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch page, ok := pages[r.URL.Path]; {
			case r.URL.Path == "/robots.txt":
				fmt.Fprint(w, "User-agent: *\nDisallow: /private/\n")
			case r.URL.Path == "/consensus" && site == 2:
				http.Redirect(w, r, "/raft", http.StatusMovedPermanently)
			case ok:
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				fmt.Fprint(w, page)
			default:
				http.NotFound(w, r)
			}
		})
	}
	return out
}

func demoPage(title, body string) string {
	return fmt.Sprintf("<!DOCTYPE html><html lang=\"en\"><head><meta charset=\"utf-8\"><title>%s</title></head><body>%s</body></html>", title, body)
}
