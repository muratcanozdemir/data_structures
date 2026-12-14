package editor

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"maps"
	"math/rand/v2"
	"mime"
	"net/http"
	"slices"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/gossip"
	"github.com/muratcanozdemir/data_structures/capstone/vclock"
)

//go:embed web
var web embed.FS

var assets = map[string]string{
	"/{$}":      "index.html",
	"/crdt.mjs": "crdt.mjs",
	"/sync.mjs": "sync.mjs",
	"/sw.js":    "sw.js",
}

const maxBody = 4 << 20

// Node is one editor server. It serves the page, answers browsers and keeps
// itself level with its peers by gossip.
type Node struct {
	store    *Store
	peers    map[string]string // name to base URL
	detector *gossip.Detector
	client   *http.Client
}

// Options let a test run servers on a simulated network. Zero values select
// the defaults.
type Options struct {
	Transport http.RoundTripper
	Seed      uint64 // makes the choice of peers repeatable
}

// NewNode makes the server called name; peers are the others.
func NewNode(name string, store *Store, peers map[string]string, options Options) *Node {
	n := &Node{
		store:    store,
		peers:    peers,
		detector: gossip.New(name, slices.Sorted(maps.Keys(peers)), 5*time.Second),
		client:   &http.Client{Timeout: 5 * time.Second, Transport: options.Transport},
	}
	if options.Seed != 0 {
		own := fnv.New64a()
		own.Write([]byte(name))
		n.detector.Rand = rand.New(rand.NewPCG(options.Seed, own.Sum64()))
	}
	return n
}

// view is what servers swap when they gossip.
type view struct {
	Beats gossip.Heartbeats       `json:"beats"`
	Docs  map[string]vclock.Clock `json:"docs"`
}

// readJSON insists on the content type, which a page of another origin cannot
// send without being allowed to.
func readJSON(w http.ResponseWriter, r *http.Request, into any) bool {
	kind, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if kind != "application/json" {
		http.Error(w, "send application/json", http.StatusUnsupportedMediaType)
		return false
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody)).Decode(into); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return false
	}
	return true
}

func reply(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(value)
}

// Handler serves the page and the two protocols.
func (n *Node) Handler() http.Handler {
	mux := http.NewServeMux()
	for pattern, file := range assets {
		mux.HandleFunc("GET "+pattern, func(w http.ResponseWriter, r *http.Request) {
			if file != "index.html" {
				w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
			}
			http.ServeFileFS(w, r, web, "web/"+file)
		})
	}
	mux.HandleFunc("POST /docs/{doc}", func(w http.ResponseWriter, r *http.Request) {
		var in Message
		name := r.PathValue("doc")
		if !validName.MatchString(name) {
			http.Error(w, "bad document name", http.StatusBadRequest)
			return
		}
		if !readJSON(w, r, &in) {
			return
		}
		out, err := n.store.Exchange(name, in)
		if err != nil {
			http.Error(w, "storing failed", http.StatusInternalServerError)
			return
		}
		reply(w, out)
	})
	mux.HandleFunc("POST /gossip", func(w http.ResponseWriter, r *http.Request) {
		var in view
		if readJSON(w, r, &in) {
			reply(w, view{n.detector.Merge(in.Beats), n.store.Clocks()})
		}
	})
	mux.HandleFunc("GET /status", func(w http.ResponseWriter, _ *http.Request) {
		alive := map[string]bool{}
		for peer := range n.peers {
			alive[peer] = n.detector.Alive(peer)
		}
		reply(w, map[string]any{"peers": alive, "docs": n.store.Clocks()})
	})
	return mux
}

func (n *Node) post(ctx context.Context, url string, in, out any) error {
	body, err := json.Marshal(in)
	if err != nil {
		return err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := n.client.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: %s", url, response.Status)
	}
	return json.NewDecoder(io.LimitReader(response.Body, maxBody)).Decode(out)
}

// Gossip performs one round: pick a peer, swap heartbeats and clocks, and
// bring each document that differs up to date on both sides.
func (n *Node) Gossip(ctx context.Context) error {
	peer, beats := n.detector.Beat()
	if peer == "" {
		return nil
	}
	mine := n.store.Clocks()
	var theirs view
	if err := n.post(ctx, n.peers[peer]+"/gossip", view{beats, mine}, &theirs); err != nil {
		return err
	}
	n.detector.Merge(theirs.Beats)

	names := maps.Clone(mine)
	maps.Copy(names, theirs.Docs)
	var failed []error
	for _, name := range slices.Sorted(maps.Keys(names)) {
		if validName.MatchString(name) && !maps.Equal(mine[name], theirs.Docs[name]) {
			failed = append(failed, n.level(ctx, peer, name, theirs.Docs[name]))
		}
	}
	return errors.Join(failed...)
}

// level swaps operations on one document until neither side learns anything.
func (n *Node) level(ctx context.Context, peer, name string, theirs vclock.Clock) error {
	for {
		// An empty message in return for theirs: what do they lack?
		out, err := n.store.Exchange(name, Message{Clock: theirs})
		if err != nil {
			return err
		}
		var in Message
		if err := n.post(ctx, n.peers[peer]+"/docs/"+name, out, &in); err != nil {
			return err
		}
		if _, err := n.store.Exchange(name, Message{Clock: in.Clock, Ops: in.Ops}); err != nil {
			return err
		}
		progressed := !maps.Equal(theirs, in.Clock)
		theirs = in.Clock
		if len(in.Ops) < batch && !(progressed && len(out.Ops) == batch) {
			return nil
		}
	}
}

// Run gossips every interval until the context ends. A peer that is down is
// simply tried again later.
func (n *Node) Run(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			n.Gossip(ctx)
		}
	}
}
