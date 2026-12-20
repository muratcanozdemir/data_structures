package translog

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strconv"
	"sync"

	"github.com/muratcanozdemir/data_structures/capstone/disk"
	"github.com/muratcanozdemir/data_structures/capstone/jsonhttp"
	"github.com/muratcanozdemir/data_structures/capstone/mlog"
	"github.com/muratcanozdemir/data_structures/capstone/record"
)

const maxEntry = 64 << 10

var errEmpty = errors.New("empty entry")

// Log is the operator's side.
type Log struct {
	trust     Trust
	key       ed25519.PrivateKey
	witnesses map[string]string // name to base URL
	client    *http.Client

	mu        sync.Mutex // guards the next five
	tree      mlog.Tree
	entries   [][]byte
	index     map[mlog.Hash]uint64 // where each entry is, by its leaf hash
	store     *record.Log
	published Checkpoint

	publishing sync.Mutex        // one publication at a time
	seen       map[string]uint64 // the size each witness last signed
}

// OpenLog loads the log kept in dir.
func OpenLog(dir string, trust Trust, key ed25519.PrivateKey, witnesses map[string]string) (*Log, error) {
	return OpenLogOn(disk.OS, dir, trust, key, witnesses)
}

// OpenLogOn is OpenLog on a given disk.
func OpenLogOn(d disk.FS, dir string, trust Trust, key ed25519.PrivateKey, witnesses map[string]string) (*Log, error) {
	store, entries, err := record.OpenOn(d, filepath.Join(dir, "entries.log"))
	if err != nil {
		return nil, err
	}
	l := &Log{trust: trust, key: key, witnesses: witnesses, client: newClient(),
		store: store, seen: map[string]uint64{}, index: map[mlog.Hash]uint64{}}
	for _, entry := range entries {
		l.keep(entry)
	}
	return l, nil
}

// Close closes the entry file.
func (l *Log) Close() error { return l.store.Close() }

// keep adds a stored entry to the tree and the index. A log written before
// entries were deduplicated may hold one twice: the first stands for both.
func (l *Log) keep(entry []byte) {
	if h := mlog.LeafHash(entry); !l.has(h) {
		l.index[h] = uint64(len(l.entries))
	}
	l.tree.Append(entry)
	l.entries = append(l.entries, entry)
}

func (l *Log) has(h mlog.Hash) bool {
	_, ok := l.index[h]
	return ok
}

// ANCHOR: add

// Add stores an entry and returns its index. It is on disk before any head that
// covers it is signed: a signed entry that got lost would look like a rewrite.
// An entry the log already holds is not stored again, and its index is returned:
// a client that lost the reply can send it again.
func (l *Log) Add(entry []byte) (_ uint64, err error) {
	defer adds.Time()(&err)
	if len(entry) == 0 {
		return 0, errEmpty
	}
	if len(entry) > maxEntry {
		return 0, errors.New("entry too large")
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if index, ok := l.index[mlog.LeafHash(entry)]; ok {
		return index, nil
	}
	if err := l.store.Append(entry); err != nil {
		return 0, err
	}
	l.keep(entry)
	return uint64(len(l.entries) - 1), nil
}

// ANCHOR_END: add

type submission struct {
	Checkpoint Checkpoint  `json:"checkpoint"`
	Old        uint64      `json:"old"` // the size the proof starts from
	Proof      []mlog.Hash `json:"proof"`
}

type cosignature struct {
	Witness   string `json:"witness"`
	Signature []byte `json:"signature"`
	Size      uint64 `json:"size"` // on refusal: the size the witness holds
}

// Publish signs the current head, collects witnesses' signatures and, if there
// are enough, makes it the head that clients see.
func (l *Log) Publish(ctx context.Context) (err error) {
	defer publications.Time()(&err)
	l.publishing.Lock()
	defer l.publishing.Unlock()
	l.mu.Lock()
	size := l.tree.Size()
	c := sign(Head{l.trust.Origin, size, l.tree.Root(size)}, l.key)
	l.mu.Unlock()
	c.Cosigs = map[string][]byte{}
	var refused []error
	for name, url := range l.witnesses {
		signature, err := l.submit(ctx, name, url, c)
		if err == nil && !l.trust.cosigned(c.Head, name, signature) {
			err = errors.New("bad signature")
		}
		if err != nil {
			refused = append(refused, fmt.Errorf("%s: %w", name, err))
			continue
		}
		c.Cosigs[name] = signature
		l.seen[name] = size
	}
	if err := l.trust.Check(c); err != nil {
		return errors.Join(append(refused, err)...)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.published = c
	return nil
}

// submit asks one witness to sign, proving that the head extends what it holds.
// If our idea of that is out of date, the witness says what it has.
func (l *Log) submit(ctx context.Context, name, url string, c Checkpoint) ([]byte, error) {
	old := l.seen[name]
	for attempt := 0; ; attempt++ {
		if old > c.Size {
			return nil, fmt.Errorf("it holds %d entries, this log only %d", old, c.Size)
		}
		l.mu.Lock()
		proof := l.tree.Consistency(old, c.Size)
		l.mu.Unlock()
		var out cosignature
		status, err := call(ctx, l.client, http.MethodPost, url+"/cosign", submission{c, old, proof}, &out)
		if status == http.StatusConflict && attempt == 0 {
			old = out.Size
			continue
		}
		return out.Signature, err
	}
}

// Latest is the newest head that enough witnesses signed.
func (l *Log) Latest() Checkpoint {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.published
}

// entry is an entry under the published head, with the proof that it is.
func (l *Log) entry(index uint64) (entryReply, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if index >= l.published.Size {
		return entryReply{}, false
	}
	return entryReply{l.entries[index], l.tree.Inclusion(index, l.published.Size), l.published}, true
}

func (l *Log) consistency(from, to uint64) ([]mlog.Hash, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if from > to || to > l.tree.Size() {
		return nil, false
	}
	return l.tree.Consistency(from, to), true
}

type added struct {
	Index uint64 `json:"index"`
}

type entryReply struct {
	Entry      []byte      `json:"entry"`
	Proof      []mlog.Hash `json:"proof"`
	Checkpoint Checkpoint  `json:"checkpoint"`
}

type proofReply struct {
	Proof []mlog.Hash `json:"proof"`
}

func number(r *http.Request, name string) (uint64, bool) {
	n, err := strconv.ParseUint(r.URL.Query().Get(name), 10, 64)
	return n, err == nil
}

// Handler serves appends, the published head and proofs.
func (l *Log) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /add", func(w http.ResponseWriter, r *http.Request) {
		entry, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxEntry))
		if err != nil {
			http.Error(w, "entry too large", http.StatusRequestEntityTooLarge)
			return
		}
		index, err := l.Add(entry)
		if errors.Is(err, errEmpty) {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if err != nil {
			http.Error(w, "storing failed", http.StatusInternalServerError)
			return
		}
		// A retry of an entry already published has nothing left to do.
		if index < l.Latest().Size {
			jsonhttp.Reply(w, added{index})
			return
		}
		// The entry is kept even if too few witnesses answer; a later
		// publication will cover it.
		if err := l.Publish(r.Context()); err != nil {
			jsonhttp.ReplyStatus(w, http.StatusAccepted, added{index})
			return
		}
		jsonhttp.Reply(w, added{index})
	})
	mux.HandleFunc("GET /checkpoint", func(w http.ResponseWriter, _ *http.Request) {
		jsonhttp.Reply(w, l.Latest())
	})
	mux.HandleFunc("GET /entry", func(w http.ResponseWriter, r *http.Request) {
		index, ok := number(r, "index")
		out, found := l.entry(index)
		if !ok || !found {
			http.Error(w, "no such published entry", http.StatusNotFound)
			return
		}
		jsonhttp.Reply(w, out)
	})
	mux.HandleFunc("GET /consistency", func(w http.ResponseWriter, r *http.Request) {
		from, ok1 := number(r, "from")
		to, ok2 := number(r, "to")
		proof, found := l.consistency(from, to)
		if !ok1 || !ok2 || !found {
			http.Error(w, "no such range", http.StatusNotFound)
			return
		}
		jsonhttp.Reply(w, proofReply{proof})
	})
	return mux
}
