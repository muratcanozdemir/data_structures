// Package translog is a transparency log: an append-only Merkle log whose
// signed heads are checked by witnesses, so that the operator cannot rewrite
// history or show different histories to different people unnoticed.
package translog

import (
	"crypto/ed25519"
	"errors"
	"fmt"

	"github.com/muratcanozdemir/data_structures/capstone/mlog"
)

// Head names the state of a log.
type Head struct {
	Origin string    `json:"origin"` // which log
	Size   uint64    `json:"size"`
	Root   mlog.Hash `json:"root"`
}

// Checkpoint is a head signed by the log, with any witnesses' signatures.
type Checkpoint struct {
	Head
	Signature []byte            `json:"signature"`
	Cosigs    map[string][]byte `json:"cosignatures,omitempty"`
}

// ANCHOR: sign

// signed is what gets signed. The role keeps a log's signature from being
// passed off as a witness's.
func (h Head) signed(role string) []byte {
	return fmt.Appendf(nil, "translog/%s\n%q\n%d\n%x\n", role, h.Origin, h.Size, h.Root)
}

func sign(head Head, key ed25519.PrivateKey) Checkpoint {
	return Checkpoint{Head: head, Signature: ed25519.Sign(key, head.signed("log"))}
}

// Trust is what a verifier knows in advance.
type Trust struct {
	Origin    string
	Log       ed25519.PublicKey
	Witnesses map[string]ed25519.PublicKey
	// Quorum is how many witnesses must have signed. With n witnesses of which
	// f may lie, two histories cannot both be accepted if 2*Quorum > n+f.
	Quorum int
}

func (t Trust) fromLog(c Checkpoint) bool {
	return c.Origin == t.Origin && ed25519.Verify(t.Log, c.signed("log"), c.Signature)
}

func (t Trust) cosigned(head Head, name string, signature []byte) bool {
	key, ok := t.Witnesses[name]
	return ok && ed25519.Verify(key, head.signed("witness"), signature)
}

// Check accepts a checkpoint signed by the log and by enough witnesses.
func (t Trust) Check(c Checkpoint) error {
	if !t.fromLog(c) {
		return errors.New("not signed by the log")
	}
	valid := 0
	for name, signature := range c.Cosigs {
		if t.cosigned(c.Head, name, signature) {
			valid++
		}
	}
	if valid < t.Quorum {
		return fmt.Errorf("%d witnesses signed, %d needed", valid, t.Quorum)
	}
	return nil
}

// ANCHOR_END: sign
