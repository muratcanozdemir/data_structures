package translog

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net/http"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/disk"
	"github.com/muratcanozdemir/data_structures/capstone/gossip"
	"github.com/muratcanozdemir/data_structures/capstone/jsonhttp"
	"github.com/muratcanozdemir/data_structures/capstone/mlog"
	"github.com/muratcanozdemir/data_structures/capstone/record"
)

// Alarm is why a witness stopped trusting the log: two heads, both signed by
// it, that cannot belong to one history.
type Alarm struct {
	Reason string     `json:"reason"`
	Mine   Checkpoint `json:"mine"`
	Theirs Checkpoint `json:"theirs"`
}

type memory struct {
	Latest Checkpoint `json:"latest"`
	Alarm  *Alarm     `json:"alarm,omitempty"`
}

// Witness signs a head only if it extends every head it signed before.
type Witness struct {
	name     string
	trust    Trust
	key      ed25519.PrivateKey
	log      string            // the log's base URL
	peers    map[string]string // other witnesses
	path     string
	disk     disk.FS
	detector *gossip.Detector
	client   *http.Client

	mu     sync.Mutex
	memory memory
}

// OpenWitness loads what the witness called name remembers in dir.
func OpenWitness(dir, name string, trust Trust, key ed25519.PrivateKey, log string, peers map[string]string) (*Witness, error) {
	return OpenWitnessOn(disk.OS, dir, name, trust, key, log, peers)
}

// OpenWitnessOn is OpenWitness on a given disk.
func OpenWitnessOn(d disk.FS, dir, name string, trust Trust, key ed25519.PrivateKey, log string, peers map[string]string) (*Witness, error) {
	w := &Witness{disk: d, name: name, trust: trust, key: key, log: log, peers: peers,
		path:     filepath.Join(dir, name+".json"),
		detector: gossip.New(name, slices.Sorted(maps.Keys(peers)), 5*time.Second),
		client:   newClient(),
	}
	w.memory.Latest.Head = Head{Origin: trust.Origin, Root: mlog.EmptyRoot()}
	if err := record.RemoveTemporaries(d, w.path); err != nil {
		return nil, err
	}
	data, err := record.ReadSealedOn(d, w.path)
	if errors.Is(err, fs.ErrNotExist) {
		return w, nil
	}
	if err != nil {
		return nil, err
	}
	// Starting afresh over a damaged file would forget what was signed.
	return w, json.Unmarshal(data, &w.memory)
}

// save writes the memory to disk and only then adopts it.
func (w *Witness) save(m memory) error {
	data, err := json.Marshal(m)
	if err != nil {
		return err
	}
	if err := record.WriteSealedOn(w.disk, w.path, data); err != nil {
		return err
	}
	w.memory = m
	return nil
}

// Latest is the last head this witness signed.
func (w *Witness) Latest() Checkpoint {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.memory.Latest
}

// Alarm is nil while the log has behaved.
func (w *Witness) Alarm() *Alarm {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.memory.Alarm
}

// raise records the first evidence against the log. The caller holds mu.
func (w *Witness) raise(reason string, theirs Checkpoint) error {
	if w.memory.Alarm != nil {
		return nil
	}
	m := w.memory
	m.Alarm = &Alarm{reason, m.Latest, theirs}
	return w.save(m)
}

var (
	errStale   = errors.New("proof starts from the wrong size")
	errRefused = errors.New("refused")
)

// ANCHOR: cosign

// Cosign signs a checkpoint that provably extends the last one signed. The new
// head reaches the disk before the signature leaves, so that a restart cannot
// make the witness sign a second history.
func (w *Witness) Cosign(s submission) (_ []byte, err error) {
	defer cosigns.Time()(&err)
	c := s.Checkpoint
	if !w.trust.fromLog(c) {
		return nil, fmt.Errorf("%w: not signed by the log", errRefused)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	held := w.memory.Latest
	switch {
	case w.memory.Alarm != nil:
		return nil, fmt.Errorf("%w: %s", errRefused, w.memory.Alarm.Reason)
	case c.Size == held.Size && c.Root != held.Root:
		// Two signatures by the log on one size need no further proof.
		err := w.raise("the log signed two heads of one size", c)
		return nil, errors.Join(errRefused, err)
	case s.Old != held.Size:
		return nil, errStale
	case !mlog.VerifyConsistency(held.Size, c.Size, s.Proof, held.Root, c.Root):
		// The proof is unsigned, so a bad one does not convict the log.
		return nil, fmt.Errorf("%w: it does not extend what was signed before", errRefused)
	}
	m := w.memory
	m.Latest = c
	m.Latest.Cosigs = nil
	if err := w.save(m); err != nil {
		return nil, err
	}
	return ed25519.Sign(w.key, c.signed("witness")), nil
}

// ANCHOR_END: cosign

// ANCHOR: compare

// compare holds another witness's head against our own. Only the log's
// signature is trusted, so a lying witness cannot frame an honest log.
func (w *Witness) compare(ctx context.Context, theirs Checkpoint) error {
	mine := w.Latest()
	if theirs.Size == 0 || mine.Size == 0 || !w.trust.fromLog(theirs) {
		return nil
	}
	small, large := mine, theirs
	if small.Size > large.Size {
		small, large = large, small
	}
	reason := ""
	if small.Size == large.Size {
		if small.Root != large.Root {
			reason = "the log signed two heads of one size"
		}
	} else {
		var out proofReply
		url := fmt.Sprintf("%s/consistency?from=%d&to=%d", w.log, small.Size, large.Size)
		status, err := call(ctx, w.client, http.MethodGet, url, nil, &out)
		switch {
		case status == http.StatusNotFound:
			reason = "the log denies having a head it signed"
		case err != nil:
			return err // unreachable: try again another time
		case !mlog.VerifyConsistency(small.Size, large.Size, out.Proof, small.Root, large.Root):
			reason = "the log cannot link two heads it signed"
		}
	}
	if reason == "" {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.raise(reason, theirs)
}

// ANCHOR_END: compare

type view struct {
	Beats gossip.Heartbeats `json:"beats"`
	Head  Checkpoint        `json:"head"`
}

// Gossip swaps heads with one other witness.
func (w *Witness) Gossip(ctx context.Context) error {
	peer, beats := w.detector.Beat()
	if peer == "" {
		return nil
	}
	return w.exchange(ctx, peer, beats)
}

func (w *Witness) exchange(ctx context.Context, peer string, beats gossip.Heartbeats) error {
	var theirs view
	if _, err := call(ctx, w.client, http.MethodPost, w.peers[peer]+"/gossip", view{beats, w.Latest()}, &theirs); err != nil {
		return err
	}
	w.detector.Merge(theirs.Beats)
	return w.compare(ctx, theirs.Head)
}

// Run gossips every interval until the context ends.
func (w *Witness) Run(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			w.Gossip(ctx)
		}
	}
}

// Handler serves the log's submissions and other witnesses' gossip.
func (w *Witness) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /cosign", func(out http.ResponseWriter, r *http.Request) {
		var in submission
		if !jsonhttp.Read(out, r, &in, maxBody) {
			return
		}
		signature, err := w.Cosign(in)
		switch {
		case errors.Is(err, errStale):
			jsonhttp.ReplyStatus(out, http.StatusConflict, cosignature{Witness: w.name, Size: w.Latest().Size})
		case errors.Is(err, errRefused):
			http.Error(out, err.Error(), http.StatusForbidden)
		case err != nil:
			http.Error(out, "storing failed", http.StatusInternalServerError)
		default:
			jsonhttp.Reply(out, cosignature{Witness: w.name, Signature: signature})
		}
	})
	mux.HandleFunc("POST /gossip", func(out http.ResponseWriter, r *http.Request) {
		var in view
		if !jsonhttp.Read(out, r, &in, maxBody) {
			return
		}
		beats := w.detector.Merge(in.Beats)
		// Failing to reach the log here only means we check again later.
		w.compare(r.Context(), in.Head)
		jsonhttp.Reply(out, view{beats, w.Latest()})
	})
	mux.HandleFunc("GET /status", func(out http.ResponseWriter, _ *http.Request) {
		alive := map[string]bool{}
		for peer := range w.peers {
			alive[peer] = w.detector.Alive(peer)
		}
		jsonhttp.Reply(out, map[string]any{"head": w.Latest(), "alarm": w.Alarm(), "peers": alive})
	})
	return mux
}
