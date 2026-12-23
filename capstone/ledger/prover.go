package ledger

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/muratcanozdemir/data_structures/capstone/disk"
	"github.com/muratcanozdemir/data_structures/capstone/record"
	"github.com/muratcanozdemir/data_structures/capstone/stark"
)

// Prover follows the replicas, proves each batch and puts it in the log. It is
// trusted for nothing: readers check all that it says. If it stops, readers
// stop seeing new batches, and another can take its place.
type Prover struct {
	config Config
	log    string // the transparency log's base URL
	dir    string // where proofs are kept
	client *http.Client

	mu     sync.Mutex // one step at a time
	state  *State
	height uint64
}

// NewProver keeps its proofs in dir and logs to the log at url.
func NewProver(dir string, config Config, url string) (*Prover, error) {
	state, err := NewState(config.Balances)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	// A directory is one prover's, so nothing is writing here yet.
	proof := func(name string) bool { return strings.HasSuffix(name, ".proof") }
	if err := record.RemoveTemporariesIn(disk.OS, dir, proof); err != nil {
		return nil, err
	}
	return &Prover{config: config, log: url, dir: dir, client: newClient(), state: state}, nil
}

func (p *Prover) path(height uint64) string {
	return filepath.Join(p.dir, strconv.FormatUint(height, 10)+".proof")
}

// next collects the following header until enough replicas have signed one.
func (p *Prover) next(ctx context.Context) (Entry, error) {
	candidates := map[string]*Entry{}
	for id, address := range p.config.Nodes {
		var out signedHeader
		url := fmt.Sprintf("http://%s/header?height=%d", address, p.height+1)
		if call(ctx, p.client, http.MethodGet, url, nil, &out) != nil {
			continue
		}
		signed := out.Header.Signed()
		if out.Header.Height != p.height+1 || !ed25519.Verify(p.config.Replicas[id], signed, out.Signature) {
			continue
		}
		e := candidates[string(signed)]
		if e == nil {
			e = &Entry{out.Header, map[string][]byte{}}
			candidates[string(signed)] = e
		}
		e.Signatures[id] = out.Signature
		if len(e.Signatures) >= p.config.Matching() {
			return *e, nil
		}
	}
	return Entry{}, errNotYet
}

// Step proves and logs the next batch, if there is one. It reports whether
// there was.
func (p *Prover) Step(ctx context.Context) (bool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	e, err := p.next(ctx)
	if errors.Is(err, errNotYet) {
		return false, nil
	}
	h := e.Header
	if h.From != p.state.Root() {
		return false, fmt.Errorf("ledger: batch %d does not follow on", h.Height)
	}
	state := p.state.Clone()
	_, err = os.Stat(p.path(h.Height))
	proved := err == nil // before a restart
	var proof *stark.Proof
	switch {
	case proved:
		for _, t := range h.Transfers {
			if err := state.Apply(t); err != nil {
				return false, err
			}
		}
	case errors.Is(err, fs.ErrNotExist):
		if proof, err = Prove(state, h.Transfers); err != nil {
			return false, fmt.Errorf("ledger: batch %d: %w", h.Height, err)
		}
	default:
		return false, err
	}
	if state.Root() != h.To {
		return false, fmt.Errorf("ledger: batch %d ends elsewhere than the replicas say", h.Height)
	}
	if !proved {
		// Logged before the proof is kept: stopping in between sends the
		// batch again, and never not at all. The log keeps one copy of an
		// identical entry, and readers ignore a second one with other
		// signatures.
		var added struct{}
		if err := call(ctx, p.client, http.MethodPost, p.log+"/add", e, &added); err != nil {
			return false, err
		}
		data, err := json.Marshal(proof)
		if err != nil {
			return false, err
		}
		if err := record.WriteFile(p.path(h.Height), data); err != nil {
			return false, err
		}
	}
	p.state, p.height = state, h.Height
	return true, nil
}

// Handler serves proofs.
func (p *Prover) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /proof", func(w http.ResponseWriter, r *http.Request) {
		height, err := strconv.ParseUint(r.URL.Query().Get("height"), 10, 64)
		if err != nil {
			http.Error(w, "bad height", http.StatusBadRequest)
			return
		}
		data, err := os.ReadFile(p.path(height))
		if err != nil {
			http.Error(w, "no such proof", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write(data)
	})
	return mux
}
