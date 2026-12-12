package ledger

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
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

// call sends in as JSON, if given, and reads the answer into out.
func call(ctx context.Context, client *http.Client, method, url string, in, out any) error {
	var body io.Reader
	if in != nil {
		data, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(data)
	}
	request, err := http.NewRequestWithContext(ctx, method, url, body)
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/json")
	if client == nil {
		client = http.DefaultClient
	}
	response, err := client.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	limited := io.LimitReader(response.Body, maxReply)
	switch response.StatusCode {
	case http.StatusOK, http.StatusAccepted:
		return json.NewDecoder(limited).Decode(out)
	case http.StatusNotFound:
		return errNotYet
	}
	text, _ := io.ReadAll(limited)
	return fmt.Errorf("%s: %s: %s", url, response.Status, strings.TrimSpace(string(text)))
}

func reply(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(value)
}
