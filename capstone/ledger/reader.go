package ledger

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/muratcanozdemir/data_structures/capstone/stark"
	"github.com/muratcanozdemir/data_structures/capstone/translog"
)

// Reader follows the ledger from the log and believes nothing it cannot check.
// It holds no balances, only the root that stands for them. It is not safe for
// concurrent use.
type Reader struct {
	config Config
	log    *translog.Client
	proofs string // base URL of whoever serves them
	client *http.Client

	index  uint64 // the next log entry to look at
	height uint64 // batches accepted
	root   Digest
}

// NewReader starts from the opening balances.
func NewReader(config Config, log *translog.Client, proofs string) (*Reader, error) {
	state, err := NewState(config.Balances)
	if err != nil {
		return nil, err
	}
	return &Reader{config: config, log: log, proofs: proofs, client: newClient(), root: state.Root()}, nil
}

// Height is how many batches have been accepted.
func (r *Reader) Height() uint64 { return r.height }

// Root stands for every balance after those batches.
func (r *Reader) Root() Digest { return r.root }

// ANCHOR: sync

// Sync checks what has appeared in the log since last time and returns the new
// batches. It stops at the first that fails.
func (r *Reader) Sync(ctx context.Context) (_ []Header, err error) {
	ctx, end := syncs.Trace(ctx)
	defer end(&err)
	// Witnessed, and an extension of every head seen before.
	head, err := r.log.Head(ctx)
	if err != nil {
		return nil, err
	}
	var out []Header
	for ; r.index < head.Size; r.index++ {
		data, err := r.log.Entry(ctx, r.index)
		if err != nil {
			return out, err
		}
		var e Entry
		// Anyone can add to the log. What consensus did not produce, or what
		// has been seen, is passed over.
		if json.Unmarshal(data, &e) != nil || e.Header.Height != r.height+1 || !r.config.ordered(e) {
			continue
		}
		if err := r.check(ctx, e.Header); errors.Is(err, errNotYet) {
			return out, nil // the proof is not out yet
		} else if err != nil {
			return out, fmt.Errorf("ledger: batch %d: %w", e.Header.Height, err)
		}
		r.height, r.root = e.Header.Height, e.Header.To
		out = append(out, e.Header)
	}
	return out, nil
}

// check holds a batch that consensus produced to the rules of the ledger. It
// does so even if every replica signed it.
func (r *Reader) check(ctx context.Context, h Header) error {
	if h.From != r.root {
		return errors.New("it does not start where the last one ended")
	}
	for _, t := range h.Transfers {
		if !r.config.authentic(t) {
			return errors.New("a transfer is not signed by the account's owner")
		}
	}
	// Balances and nonces: the proof.
	air, err := statement(h.From, h.To, h.Transfers)
	if err != nil {
		return err
	}
	var proof stark.Proof
	url := fmt.Sprintf("%s/proof?height=%d", r.proofs, h.Height)
	if err := call(ctx, r.client, http.MethodGet, url, nil, &proof); err != nil {
		return err
	}
	return stark.Verify(air, traceLength(len(h.Transfers)), &proof)
}

// ANCHOR_END: sync
