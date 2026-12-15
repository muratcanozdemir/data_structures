package ledger

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/bftnode"
	"github.com/muratcanozdemir/data_structures/capstone/jsonhttp"
)

const (
	maxTransfer    = 1 << 10
	requestTimeout = 5 * time.Second
)

// Options tune timing and testing. Zero values select the defaults.
type Options struct {
	Tick time.Duration
	// Transport carries messages to other replicas; nil means real HTTP.
	Transport http.RoundTripper
}

// outcome is what became of a transfer: the batch it went into, or why not.
type outcome struct {
	height  uint64
	refused string
}

// Replica takes part in consensus and keeps the accounts. It does not prove
// anything. Everything is rebuilt after a restart by replaying the blocks.
type Replica struct {
	id     string
	key    ed25519.PrivateKey
	config Config
	node   *bftnode.Node

	// Guarded by the node's lock.
	state   *State
	headers []Header
	applied map[string]uint64 // signature of a transfer -> the batch it is in
	waiters map[string][]chan outcome
}

// OpenReplica recovers a replica from dir and starts it.
func OpenReplica(id, dir string, config Config, key ed25519.PrivateKey, options Options) (*Replica, error) {
	state, err := NewState(config.Balances)
	if err != nil {
		return nil, err
	}
	r := &Replica{id: id, key: key, config: config, state: state,
		applied: map[string]uint64{}, waiters: map[string][]chan outcome{}}
	r.node, err = bftnode.Open(bftnode.Config{ID: id, Nodes: config.Nodes, Replicas: config.Replicas,
		Key: key, Dir: dir, Tick: options.Tick, Transport: options.Transport, Apply: r.apply})
	if err != nil {
		return nil, err
	}
	return r, nil
}

// Close stops the replica.
func (r *Replica) Close() error { return r.node.Close() }

// ANCHOR: apply

// apply carries out one block's transfers and cuts what succeeded into batches
// small enough to prove. Every honest replica cuts them the same way. A leader
// may have made a command up, or put an old one in again: the signature and
// the nonce catch those.
func (r *Replica) apply(commands [][]byte) {
	var batch []Transfer
	from := r.state.Root()
	cut := func() {
		if len(batch) == 0 {
			return
		}
		to := r.state.Root()
		r.headers = append(r.headers, Header{uint64(len(r.headers)) + 1, from, to, batch})
		for _, t := range batch {
			r.applied[string(t.Signature)] = uint64(len(r.headers))
			r.answer(t, outcome{height: uint64(len(r.headers))})
		}
		from, batch = to, nil
	}
	for _, data := range commands {
		var t Transfer
		if json.Unmarshal(data, &t) != nil || !r.config.authentic(t) {
			continue
		}
		if err := r.state.Apply(t); err != nil {
			// A repeat of one that succeeded is not news.
			if _, done := r.applied[string(t.Signature)]; !done && !slices.ContainsFunc(batch,
				func(b Transfer) bool { return string(b.Signature) == string(t.Signature) }) {
				r.answer(t, outcome{refused: err.Error()})
			}
			continue
		}
		if batch = append(batch, t); len(batch) == MaxBatch {
			cut()
		}
	}
	cut()
}

// ANCHOR_END: apply

func (r *Replica) answer(t Transfer, o outcome) {
	for _, done := range r.waiters[string(t.Signature)] {
		done <- o
	}
	delete(r.waiters, string(t.Signature))
}

type accepted struct {
	Height uint64 `json:"height"`
}

type signedHeader struct {
	Header    Header `json:"header"`
	Replica   string `json:"replica"`
	Signature []byte `json:"signature"`
}

// Handler serves transfers, signed headers and other replicas.
func (r *Replica) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("POST /hotstuff", r.node)
	mux.HandleFunc("POST /transfer", r.serveTransfer)
	mux.HandleFunc("GET /header", func(w http.ResponseWriter, request *http.Request) {
		height, err := strconv.ParseUint(request.URL.Query().Get("height"), 10, 64)
		var header Header
		found := false
		r.node.Locked(func() {
			if err == nil && height >= 1 && height <= uint64(len(r.headers)) {
				header, found = r.headers[height-1], true
			}
		})
		if !found {
			http.Error(w, "no such batch", http.StatusNotFound)
			return
		}
		jsonhttp.Reply(w, signedHeader{header, r.id, ed25519.Sign(r.key, header.Signed())})
	})
	return mux
}

func (r *Replica) serveTransfer(w http.ResponseWriter, request *http.Request) {
	data, err := io.ReadAll(http.MaxBytesReader(w, request.Body, maxTransfer))
	var t Transfer
	if err == nil {
		err = json.Unmarshal(data, &t)
	}
	if err != nil || !r.config.authentic(t) {
		http.Error(w, "not a transfer signed by the account's owner", http.StatusForbidden)
		return
	}
	o, err := r.run(request.Context(), t, data)
	switch {
	case err != nil:
		http.Error(w, "outcome unknown: "+err.Error(), http.StatusGatewayTimeout)
	case o.refused != "":
		http.Error(w, o.refused, http.StatusConflict)
	default:
		jsonhttp.Reply(w, accepted{o.height})
	}
}

// run queues the transfer and waits until it has been carried out or refused.
func (r *Replica) run(ctx context.Context, t Transfer, data []byte) (outcome, error) {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	done := make(chan outcome, 1)
	r.node.Locked(func() {
		if height, ok := r.applied[string(t.Signature)]; ok {
			done <- outcome{height: height}
			return
		}
		r.waiters[string(t.Signature)] = append(r.waiters[string(t.Signature)], done)
		r.node.Submit(data)
	})
	select {
	case o := <-done:
		return o, nil
	case <-ctx.Done():
		return outcome{}, ctx.Err()
	case <-r.node.Done():
		return outcome{}, errors.New("shutting down")
	}
}

// ANCHOR: send

// Send gives a transfer to every replica and returns the batch that enough of
// them put it in. An error leaves it unknown whether it was carried out.
func Send(ctx context.Context, client *http.Client, config Config, t Transfer) (uint64, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel() // the stragglers are not needed
	type answer struct {
		height uint64
		err    error
	}
	answers := make(chan answer, len(config.Nodes))
	for _, address := range config.Nodes {
		go func() {
			var out accepted
			err := call(ctx, client, http.MethodPost, "http://"+address+"/transfer", t, &out)
			answers <- answer{out.Height, err}
		}()
	}
	count := map[uint64]int{}
	var failures []error
	for range config.Nodes {
		a := <-answers
		if a.err != nil {
			failures = append(failures, a.err)
		} else if count[a.height]++; count[a.height] == config.Matching() {
			return a.height, nil
		}
	}
	return 0, errors.Join(append([]error{errors.New("not enough replicas agree")}, failures...)...)
}

// ANCHOR_END: send
