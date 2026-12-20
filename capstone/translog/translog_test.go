package translog

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/muratcanozdemir/data_structures/capstone/disk"
	"github.com/muratcanozdemir/data_structures/capstone/jsonhttp"
	"github.com/muratcanozdemir/data_structures/capstone/record"
)

// door is a server whose handler can be swapped, as if a process restarted or
// an operator chose what to show.
type door struct {
	*httptest.Server
	handler atomic.Pointer[http.Handler]
}

func (d *door) set(h http.Handler) { d.handler.Store(&h) }

func newDoor(t *testing.T) *door {
	d := &door{}
	d.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		(*d.handler.Load()).ServeHTTP(w, r)
	}))
	t.Cleanup(d.Close)
	return d
}

var names = []string{"w1", "w2", "w3", "w4"}

type world struct {
	t         *testing.T
	trust     Trust
	logKey    ed25519.PrivateKey
	keys      map[string]ed25519.PrivateKey
	dirs      map[string]string
	logDoor   *door
	doors     map[string]*door
	urls      map[string]string
	witnesses map[string]*Witness
}

func newKey(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey) {
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return public, private
}

func newWorld(t *testing.T) *world {
	w := &world{t: t, keys: map[string]ed25519.PrivateKey{}, dirs: map[string]string{},
		doors: map[string]*door{}, urls: map[string]string{}, witnesses: map[string]*Witness{},
		logDoor: newDoor(t)}
	public, private := newKey(t)
	w.logKey = private
	w.trust = Trust{Origin: "test", Log: public, Witnesses: map[string]ed25519.PublicKey{}, Quorum: 3}
	for _, name := range names {
		w.trust.Witnesses[name], w.keys[name] = newKey(t)
		w.dirs[name] = t.TempDir()
		w.doors[name] = newDoor(t)
		w.urls[name] = w.doors[name].URL
	}
	for _, name := range names {
		w.start(name)
	}
	return w
}

// start opens a witness, or reopens it after a restart.
func (w *world) start(name string) {
	peers := map[string]string{}
	for peer, url := range w.urls {
		if peer != name {
			peers[peer] = url
		}
	}
	witness, err := OpenWitness(w.dirs[name], name, w.trust, w.keys[name], w.logDoor.URL, peers)
	if err != nil {
		w.t.Fatal(err)
	}
	w.witnesses[name] = witness
	w.doors[name].set(witness.Handler())
}

// log makes a log holding the entries, reaching only the named witnesses.
func (w *world) log(reach []string, entries ...string) *Log {
	l := w.open(w.t.TempDir(), reach)
	w.add(l, entries...)
	return l
}

func (w *world) open(dir string, reach []string) *Log {
	urls := map[string]string{}
	for _, name := range reach {
		urls[name] = w.urls[name]
	}
	l, err := OpenLog(dir, w.trust, w.logKey, urls)
	if err != nil {
		w.t.Fatal(err)
	}
	w.t.Cleanup(func() { l.Close() })
	return l
}

func (w *world) add(l *Log, entries ...string) {
	for _, entry := range entries {
		if _, err := l.Add([]byte(entry)); err != nil {
			w.t.Fatal(err)
		}
	}
}

func publish(t *testing.T, l *Log) {
	t.Helper()
	if err := l.Publish(context.Background()); err != nil {
		t.Fatal(err)
	}
}

// gossipAll has every witness compare heads with every other.
func (w *world) gossipAll() {
	for _, name := range names {
		for peer := range w.witnesses[name].peers {
			if err := w.witnesses[name].exchange(context.Background(), peer, nil); err != nil {
				w.t.Fatal(err)
			}
		}
	}
}

func (w *world) alarms() (n int) {
	for _, witness := range w.witnesses {
		if witness.Alarm() != nil {
			n++
		}
	}
	return n
}

func TestAppendAndRead(t *testing.T) {
	w := newWorld(t)
	dir := t.TempDir()
	l := w.open(dir, names)
	w.logDoor.set(l.Handler())
	client := NewClient(w.trust, w.logDoor.URL)
	add := func(entry string) {
		t.Helper()
		response, err := http.Post(w.logDoor.URL+"/add", "text/plain", strings.NewReader(entry))
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if response.StatusCode != http.StatusOK {
			t.Fatal(response.Status)
		}
	}
	read := func(index uint64, want string, signatures int) {
		t.Helper()
		got, err := client.Entry(context.Background(), index)
		if err != nil || string(got) != want {
			t.Fatalf("entry %d = %q, %v", index, got, err)
		}
		if n := len(l.Latest().Cosigs); n != signatures {
			t.Fatalf("%d signatures, want %d", n, signatures)
		}
	}
	for i, entry := range []string{"a", "b", "c"} {
		add(entry)
		read(uint64(i), entry, 4)
	}

	// One witness may be away, and is brought up to date when it returns.
	w.doors["w4"].set(http.NotFoundHandler())
	add("d")
	add("e")
	read(4, "e", 3)
	w.start("w4")
	add("f")
	read(5, "f", 4)

	// A restarted log reads its entries back and learns what witnesses hold.
	l.Close()
	l = w.open(dir, names)
	w.logDoor.set(l.Handler())
	add("g")
	read(0, "a", 4)
	read(6, "g", 4)

	w.gossipAll()
	if n := w.alarms(); n != 0 {
		t.Fatalf("%d false alarms", n)
	}
}

// The operator keeps two histories and w4 signs whatever it is given. Only one
// history can gather a quorum.
func TestForkCannotBothReachQuorum(t *testing.T) {
	w := newWorld(t)
	liar := w.keys["w4"]
	w.doors["w4"].set(http.HandlerFunc(func(out http.ResponseWriter, r *http.Request) {
		var in submission
		if jsonhttp.Read(out, r, &in, maxBody) {
			jsonhttp.Reply(out, cosignature{Signature: ed25519.Sign(liar, in.Checkpoint.signed("witness"))})
		}
	}))
	honest := w.log([]string{"w1", "w2", "w4"}, "pay alice")
	publish(t, honest)
	forked := w.log([]string{"w3", "w4"}, "pay mallory")
	if err := forked.Publish(context.Background()); err == nil {
		t.Fatal("a fork was published")
	}
	// Even offered to everyone, it stays short.
	forked.witnesses = w.urls
	if err := forked.Publish(context.Background()); err == nil {
		t.Fatal("a fork was published")
	}
}

func TestGossipExposesSplitView(t *testing.T) {
	// With different sizes, the log either lacks the longer history, or has it
	// and so offers a proof that does not fit the shorter one.
	for name, extra := range map[string]struct{ one, other []string }{
		"same size":                  {},
		"log lacks the longer one":   {other: []string{"more", "still more"}},
		"log's proof does not match": {one: []string{"more", "still more"}},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.trust.Quorum = 1 // too low to prevent a fork
			for _, n := range names {
				w.start(n)
			}
			one := w.log(names[:2], append([]string{"shared", "pay alice"}, extra.one...)...)
			publish(t, one)
			other := w.log(names[2:], append([]string{"shared", "pay mallory"}, extra.other...)...)
			publish(t, other)
			w.logDoor.set(one.Handler())
			if w.alarms() != 0 {
				t.Fatal("alarm before the witnesses had compared")
			}
			w.gossipAll()
			if w.alarms() != 4 {
				t.Fatalf("%d of 4 witnesses noticed", w.alarms())
			}
			a := w.witnesses["w1"].Alarm()
			if !w.trust.fromLog(a.Mine) || !w.trust.fromLog(a.Theirs) {
				t.Fatalf("the evidence is not signed by the log: %+v", a)
			}
		})
	}
}

// The operator restores an old copy and carries on. Witnesses remember, even
// after restarting.
func TestRewriteAfterRestartIsRefused(t *testing.T) {
	w := newWorld(t)
	publish(t, w.log(names, "a", "b", "c"))
	for _, name := range names {
		w.start(name)
	}
	rewritten := w.log(names, "a", "x", "c", "d")
	if err := rewritten.Publish(context.Background()); err == nil {
		t.Fatal("rewritten history was signed")
	}
	shorter := w.log(names, "a", "b")
	if err := shorter.Publish(context.Background()); err == nil {
		t.Fatal("a shorter history was signed")
	}
}

func TestClientRefusesRewrite(t *testing.T) {
	w := newWorld(t)
	w.trust.Quorum = 0 // no witnesses: the client's own memory must do
	first := w.log(nil, "a", "b")
	publish(t, first)
	w.logDoor.set(first.Handler())
	client := NewClient(w.trust, w.logDoor.URL)
	if _, err := client.Entry(context.Background(), 1); err != nil {
		t.Fatal(err)
	}
	for _, history := range [][]string{{"a", "x"}, {"a", "x", "c"}, {"a"}} {
		other := w.log(nil, history...)
		publish(t, other)
		w.logDoor.set(other.Handler())
		if _, err := client.Entry(context.Background(), 0); err == nil {
			t.Errorf("accepted %v after a, b", history)
		}
	}
}

// The log serves a published head but swaps the entry under it.
func TestClientRefusesWrongEntry(t *testing.T) {
	w := newWorld(t)
	l := w.log(names, "pay alice", "b")
	publish(t, l)
	w.logDoor.set(http.HandlerFunc(func(out http.ResponseWriter, _ *http.Request) {
		answer, _ := l.entry(0)
		answer.Entry = []byte("pay mallory")
		jsonhttp.Reply(out, answer)
	}))
	if got, err := NewClient(w.trust, w.logDoor.URL).Entry(context.Background(), 0); err == nil {
		t.Fatalf("accepted %q", got)
	}
}

// A witness cannot convict an honest log with a head the log never signed.
func TestForgedHeadIsIgnored(t *testing.T) {
	w := newWorld(t)
	l := w.log(names, "a")
	publish(t, l)
	_, stranger := newKey(t)
	forged := sign(Head{Origin: "test", Size: 1}, stranger)
	if err := w.witnesses["w1"].compare(context.Background(), forged); err != nil || w.alarms() != 0 {
		t.Fatal("a forged head raised an alarm", err)
	}
}

func TestQuorumCountsOnlyKnownWitnesses(t *testing.T) {
	w := newWorld(t)
	l := w.log(names, "a")
	publish(t, l)
	c := l.Latest()
	good := c.Cosigs["w1"]
	c.Cosigs = map[string][]byte{"w1": good, "w2": good, "stranger": good}
	if w.trust.Check(c) == nil {
		t.Fatal("one signature was counted more than once")
	}
}

// An empty record would look like the zeros a power cut leaves.
func TestEmptyEntryRefused(t *testing.T) {
	l, err := OpenLog(t.TempDir(), Trust{}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	w := httptest.NewRecorder()
	l.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/add", nil))
	if w.Code != http.StatusBadRequest {
		t.Errorf("adding nothing: %d %s", w.Code, w.Body)
	}
}

// A client that lost the reply sends the entry again, and gets the same index.
func TestRetriedAddIsLoggedOnce(t *testing.T) {
	w := newWorld(t)
	dir := t.TempDir()
	l := w.open(dir, names)
	add := func(entry string, status int, index uint64) {
		t.Helper()
		response := httptest.NewRecorder()
		l.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/add", strings.NewReader(entry)))
		var out added
		if err := json.Unmarshal(response.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		if response.Code != status || out.Index != index {
			t.Fatalf("adding %q: %d, index %d; want %d, index %d", entry, response.Code, out.Index, status, index)
		}
	}
	add("a", http.StatusOK, 0)

	// Too few witnesses: the entry is kept, and the retry is not a second one.
	for _, name := range names {
		w.doors[name].set(http.NotFoundHandler())
	}
	add("b", http.StatusAccepted, 1)
	add("b", http.StatusAccepted, 1)
	add("a", http.StatusOK, 0) // published before, so no witness is needed
	for _, name := range names {
		w.start(name)
	}
	add("b", http.StatusOK, 1)

	// The log remembers across a restart.
	l.Close()
	l = w.open(dir, names)
	add("b", http.StatusOK, 1) // and publishes it again
	add("c", http.StatusOK, 2)
	if len(l.entries) != 3 {
		t.Fatalf("%d entries, want 3", len(l.entries))
	}
}

func TestConcurrentRetriesAddOnce(t *testing.T) {
	l := newWorld(t).log(nil)
	var group sync.WaitGroup
	for range 20 {
		group.Go(func() {
			if index, err := l.Add([]byte("same")); index != 0 || err != nil {
				t.Errorf("index %d, %v", index, err)
			}
		})
	}
	group.Wait()
	if len(l.entries) != 1 {
		t.Fatalf("%d entries, want 1", len(l.entries))
	}
}

// A log from before deduplication may hold an entry twice. It opens as it is,
// since what was signed cannot change, and a retry gets the first index.
func TestOldDuplicatesAreKept(t *testing.T) {
	dir := t.TempDir()
	store, _, err := record.OpenOn(disk.OS, filepath.Join(dir, "entries.log"))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range []string{"a", "b", "a"} {
		if err := store.Append([]byte(entry)); err != nil {
			t.Fatal(err)
		}
	}
	store.Close()
	l := newWorld(t).open(dir, nil)
	index, err := l.Add([]byte("a"))
	if index != 0 || err != nil || l.tree.Size() != 3 {
		t.Fatalf("index %d, size %d, %v", index, l.tree.Size(), err)
	}
}
