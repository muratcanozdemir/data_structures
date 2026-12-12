package ledger

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/translog"
)

func key(name string) ed25519.PrivateKey {
	seed := sha256.Sum256([]byte(name))
	return ed25519.NewKeyFromSeed(seed[:])
}

func public(name string) ed25519.PublicKey { return key(name).Public().(ed25519.PublicKey) }

// door is a server whose handler is set once its address is known, and can be
// changed, as if a process restarted or started to lie.
type door struct {
	*httptest.Server
	handler atomic.Pointer[http.Handler]
}

func (d *door) set(h http.Handler) { d.handler.Store(&h) }

func newDoor(t *testing.T) *door {
	d := &door{}
	d.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if h := d.handler.Load(); h != nil {
			(*h).ServeHTTP(w, r)
			return
		}
		http.Error(w, "down", http.StatusServiceUnavailable)
	}))
	t.Cleanup(d.Close)
	return d
}

var replicaNames = []string{"r1", "r2", "r3", "r4"}

type world struct {
	t           *testing.T
	config      Config
	doors       map[string]*door
	dirs        map[string]string
	replicas    map[string]*Replica
	trust       translog.Trust
	log, proofs *door
	prover      *Prover
	proofDir    string
	ctx         context.Context
}

// newWorld is four replicas, a witnessed log and a prover. Account 0 starts
// with 100 and account 1 with 20.
func newWorld(t *testing.T) *world {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	t.Cleanup(cancel)
	w := &world{t: t, ctx: ctx, doors: map[string]*door{}, dirs: map[string]string{},
		replicas: map[string]*Replica{}, log: newDoor(t), proofs: newDoor(t), proofDir: t.TempDir()}
	w.config = Config{Nodes: map[string]string{}, Replicas: map[string]ed25519.PublicKey{},
		Owners:   []ed25519.PublicKey{public("alice"), public("bob"), public("carol")},
		Balances: []uint64{100, 20}}
	for _, id := range replicaNames {
		w.doors[id], w.dirs[id] = newDoor(t), t.TempDir()
		w.config.Nodes[id] = strings.TrimPrefix(w.doors[id].URL, "http://")
		w.config.Replicas[id] = public(id)
	}
	for _, id := range replicaNames {
		w.start(id)
	}

	w.trust = translog.Trust{Origin: "ledger", Log: public("log"),
		Witnesses: map[string]ed25519.PublicKey{}, Quorum: 2}
	witnesses := map[string]string{}
	for _, name := range []string{"w1", "w2", "w3"} {
		w.trust.Witnesses[name] = public(name)
		d := newDoor(t)
		witness, err := translog.OpenWitness(t.TempDir(), name, w.trust, key(name), w.log.URL, nil)
		if err != nil {
			t.Fatal(err)
		}
		d.set(witness.Handler())
		witnesses[name] = d.URL
	}
	log, err := translog.OpenLog(t.TempDir(), w.trust, key("log"), witnesses)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { log.Close() })
	w.log.set(log.Handler())
	w.startProver()
	return w
}

func (w *world) start(id string) {
	r, err := OpenReplica(id, w.dirs[id], w.config, key(id), Options{Tick: 10 * time.Millisecond})
	if err != nil {
		w.t.Fatal(err)
	}
	w.replicas[id] = r
	w.doors[id].set(r.Handler())
	w.t.Cleanup(func() { r.Close() })
}

func (w *world) startProver() {
	p, err := NewProver(w.proofDir, w.config, w.log.URL)
	if err != nil {
		w.t.Fatal(err)
	}
	w.prover = p
	w.proofs.set(p.Handler())
}

func (w *world) reader() *Reader {
	r, err := NewReader(w.config, translog.NewClient(w.trust, w.log.URL), w.proofs.URL)
	if err != nil {
		w.t.Fatal(err)
	}
	return r
}

func (w *world) send(from string, t Transfer) (uint64, error) {
	ctx, cancel := context.WithTimeout(w.ctx, 20*time.Second)
	defer cancel()
	return Send(ctx, nil, w.config, t.Sign(key(from)))
}

// prove logs every batch the replicas have, and says how many there were.
func (w *world) prove() (n int) {
	for {
		more, err := w.prover.Step(w.ctx)
		if err != nil {
			w.t.Fatal(err)
		}
		if !more {
			return n
		}
		n++
	}
}

func (w *world) sync(r *Reader) int {
	batches, err := r.Sync(w.ctx)
	if err != nil {
		w.t.Fatal(err)
	}
	return len(batches)
}

// root is what a replica holds.
func (w *world) root(id string) (root Digest) {
	r := w.replicas[id]
	r.node.Locked(func() { root = r.state.Root() })
	return root
}

func TestEndToEnd(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	for i, step := range []struct {
		from string
		t    Transfer
	}{
		{"alice", move(0, 1, 60, 0)},
		{"bob", move(1, 2, 75, 0)}, // more than Bob started with
		{"carol", move(2, 0, 5, 0)},
	} {
		if height, err := w.send(step.from, step.t); err != nil || height != uint64(i+1) {
			t.Fatalf("transfer %d: batch %d, %v", i, height, err)
		}
	}
	// Sent again, it is not carried out again, and says where it went.
	if height, err := w.send("alice", move(0, 1, 60, 0)); err != nil || height != 1 {
		t.Errorf("repeat: batch %d, %v", height, err)
	}
	for name, refused := range map[string]struct {
		from string
		t    Transfer
	}{
		"overdraft":        {"alice", move(0, 1, 1000, 1)},
		"an old nonce":     {"alice", move(0, 1, 1, 0)},
		"another's money":  {"bob", move(0, 1, 1, 1)},
		"no such account":  {"alice", move(0, Accounts, 1, 1)},
		"an unowned payer": {"alice", move(50, 0, 0, 0)},
	} {
		if _, err := w.send(refused.from, refused.t); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}

	if n := w.prove(); n != 3 {
		t.Fatalf("%d batches proven", n)
	}
	reader := w.reader()
	if n := w.sync(reader); n != 3 || reader.Height() != 3 {
		t.Fatalf("%d batches read", n)
	}
	if reader.Root() != w.root("r1") {
		t.Error("the reader and a replica disagree about where the ledger is")
	}
	if n := w.sync(reader); n != 0 {
		t.Errorf("%d batches read twice", n)
	}

	// A replica and the prover start again from what is on disk.
	w.replicas["r2"].Close()
	w.start("r2")
	w.startProver()
	if _, err := w.send("alice", move(0, 2, 1, 1)); err != nil {
		t.Fatal(err)
	}
	w.prove()
	if n := w.sync(reader); n != 1 || reader.Root() != w.root("r2") {
		t.Errorf("after restarts: %d batches", n)
	}
	// Someone new reads it all from the start.
	if n := w.sync(w.reader()); n != 4 {
		t.Errorf("a new reader got %d batches", n)
	}
}

// add puts something in the log, as anyone can.
func (w *world) add(entry any) {
	var added struct{}
	if err := call(w.ctx, http.DefaultClient, http.MethodPost, w.log.URL+"/add", entry, &added); err != nil {
		w.t.Fatal(err)
	}
}

func signedBy(h Header, replicas ...string) Entry {
	e := Entry{h, map[string][]byte{}}
	for _, id := range replicas {
		e.Signatures[id] = ed25519.Sign(key(id), h.Signed())
	}
	return e
}

func TestWhatTooFewSignedIsPassedOver(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	root := w.reader().Root()
	invented := Header{1, root, root, []Transfer{move(0, 1, 1, 0).Sign(key("alice"))}}
	w.add("not even a header")
	w.add(signedBy(invented, "r4"))            // one liar
	w.add(signedBy(invented, "r4", "mallory")) // and a friend of theirs
	if _, err := w.send("alice", move(0, 1, 2, 0)); err != nil {
		t.Fatal(err)
	}
	w.prove()
	if n := w.sync(w.reader()); n != 1 {
		t.Errorf("%d batches read", n)
	}
}

// Every replica can lie, and every one of them can sign. The reader still
// refuses what the rules do not allow.
func TestAllReplicasLying(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	// An honest batch elsewhere, to have a genuine proof to show.
	s := state(t, w.config.Balances...)
	start := s.Root()
	honest := move(0, 1, 10, 0).Sign(key("alice"))
	proof, err := Prove(s, []Transfer{honest})
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(proof)
	if err != nil {
		t.Fatal(err)
	}
	w.proofs.set(http.HandlerFunc(func(out http.ResponseWriter, _ *http.Request) { out.Write(data) }))

	rich := state(t, 1_000_000, 20).Root()
	overdraft := move(0, 1, 500, 0).Sign(key("alice"))
	forged := move(0, 1, 10, 0).Sign(key("mallory"))
	for name, lie := range map[string]Header{
		"money from nothing":          {1, start, rich, []Transfer{honest}},
		"a transfer of other amounts": {1, start, s.Root(), []Transfer{move(0, 1, 11, 0).Sign(key("alice"))}},
		"spending what is not there":  {1, start, s.Root(), []Transfer{overdraft}},
		"a transfer nobody signed":    {1, start, s.Root(), []Transfer{forged}},
		"another starting point":      {1, rich, s.Root(), []Transfer{honest}},
		"a batch of nothing":          {1, start, rich, nil},
	} {
		w := newWorld(t)
		w.proofs.set(http.HandlerFunc(func(out http.ResponseWriter, _ *http.Request) { out.Write(data) }))
		w.add(signedBy(lie, replicaNames...))
		reader := w.reader()
		if batches, err := reader.Sync(w.ctx); err == nil || len(batches) != 0 || reader.Root() != start {
			t.Errorf("%s: accepted (%v)", name, err)
		}
	}
	// The same signatures on the truth are accepted, so it was the lie.
	w.add(signedBy(Header{1, start, s.Root(), []Transfer{honest}}, replicaNames...))
	if n := w.sync(w.reader()); n != 1 {
		t.Error(fmt.Sprint("the honest batch was refused: ", n))
	}
}
