package ledger

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/jsonhttp"
)

// Config is what replicas, clients, the prover and readers all know in advance.
type Config struct {
	Nodes    map[string]string            `json:"nodes"`    // replica ID -> host:port
	Replicas map[string]ed25519.PublicKey `json:"replicas"` // replica ID -> key
	Owners   []ed25519.PublicKey          `json:"owners"`   // of the first accounts
	Balances []uint64                     `json:"balances"` // what they start with
}

// Matching is how many replicas must say the same for it to be believed: one
// more than could all be lying.
func (c Config) Matching() int { return (len(c.Replicas)-1)/3 + 1 }

// authentic reports whether the sender's owner signed the transfer.
func (c Config) authentic(t Transfer) bool {
	return t.From >= 0 && t.From < len(c.Owners) && len(c.Owners[t.From]) == ed25519.PublicKeySize &&
		ed25519.Verify(c.Owners[t.From], t.signed(), t.Signature)
}

// ANCHOR: header

// Header describes one batch: where it starts, what it does and where it ends.
type Header struct {
	Height    uint64     `json:"height"` // the first batch is 1
	From      Digest     `json:"from"`
	To        Digest     `json:"to"`
	Transfers []Transfer `json:"transfers"`
}

// Signed is what a replica signs.
func (h Header) Signed() []byte {
	data, err := json.Marshal(h)
	if err != nil {
		panic(err) // nothing in a header can fail to encode
	}
	return append([]byte("ledger/header\n"), data...)
}

// Entry is what goes in the transparency log: a header, and the signatures of
// enough replicas to show that consensus produced it.
type Entry struct {
	Header     Header            `json:"header"`
	Signatures map[string][]byte `json:"signatures"`
}

// ordered reports whether at least one honest replica signed the header.
func (c Config) ordered(e Entry) bool {
	valid := 0
	for id, signature := range e.Signatures {
		if key, ok := c.Replicas[id]; ok && ed25519.Verify(key, e.Header.Signed(), signature) {
			valid++
		}
	}
	return valid >= c.Matching()
}

// ANCHOR_END: header

const maxReply = 8 << 20

func newClient() *http.Client { return &http.Client{Timeout: 10 * time.Second} }

var errNotYet = errors.New("ledger: not there yet")

// call is jsonhttp.Call, with errNotYet for what is not there.
func call(ctx context.Context, client *http.Client, method, url string, in, out any) error {
	err := jsonhttp.Call(ctx, client, method, url, in, out, maxReply)
	var refused *jsonhttp.Error
	if errors.As(err, &refused) && refused.Code == http.StatusNotFound {
		return errNotYet
	}
	return err
}

func reply(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(value)
}
