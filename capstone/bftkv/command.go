// Package bftkv is a key-value store replicated with HotStuff, correct while
// fewer than a third of its replicas lie. Clients sign what they ask, so that
// no replica can make up a write, and believe only what more replicas say than
// could all be lying.
//
// There is no TLS, and no limit on who may send consensus messages: signatures
// stop forgery, not flooding. Run it only on a trusted network.
package bftkv

import (
	"crypto/ed25519"
	"fmt"
)

// Operations a command can carry. Reads go through consensus too.
const (
	OpGet = iota + 1
	OpPut
	OpDelete
)

// Command is one signed client request. Seq must rise with each command a
// client sends, one at a time: a command that is not newer than the client's
// last is not carried out.
type Command struct {
	Client    string `json:"client"`
	Seq       uint64 `json:"seq"`
	Op        int    `json:"op"`
	Key       string `json:"key"`
	Value     []byte `json:"value,omitempty"`
	Signature []byte `json:"signature"`
}

func (c Command) signed() []byte {
	return fmt.Appendf(nil, "bftkv\n%q\n%d\n%d\n%q\n%x\n", c.Client, c.Seq, c.Op, c.Key, c.Value)
}

// Sign signs the command with the client's key.
func (c Command) Sign(key ed25519.PrivateKey) Command {
	c.Signature = ed25519.Sign(key, c.signed())
	return c
}

// Reply is the result of a command. Honest replicas give identical ones.
type Reply struct {
	Found bool   `json:"found"`
	Value []byte `json:"value,omitempty"`
}

// Config is the same for every replica and client. Membership is fixed.
type Config struct {
	Nodes    map[string]string            // replica ID -> host:port
	Replicas map[string]ed25519.PublicKey // replica ID -> key
	Clients  map[string]ed25519.PublicKey // who may issue commands
}

// authentic reports whether the client named really issued the command.
func (c Config) authentic(command Command) bool {
	key, ok := c.Clients[command.Client]
	return ok && ed25519.Verify(key, command.signed(), command.Signature)
}

// Matching is how many replicas must give a client the same reply: one more
// than could all be lying.
func (c Config) Matching() int { return (len(c.Nodes)-1)/3 + 1 }
