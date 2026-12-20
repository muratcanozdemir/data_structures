package distsql

import (
	"crypto/sha256"
	"errors"

	"github.com/muratcanozdemir/data_structures/capstone/gobs"
)

var (
	// ErrStale means the client has had a later request committed, so this
	// one is an old copy.
	ErrStale = errors.New("a later request of this client has committed")
	// ErrReused means the number was used for a different request.
	ErrReused = errors.New("this request number was used for another statement")
)

const maxClient = 128

// requestKey is where the last committed request of a client is kept. The SQL
// layer's keys begin with other letters.
func requestKey(client string) string { return "n/" + client }

type answered struct {
	Seq     uint64
	Request [sha256.Size]byte
	Reply   []byte
}

// ANCHOR: once

// Answered reports whether the client's request number seq has committed, as of
// the start of this transaction, and if so what it was answered. request is
// what was asked, to catch a number used twice.
func (t *Txn) Answered(client string, seq uint64, request string) (reply []byte, done bool, err error) {
	data, err := t.Get(requestKey(client))
	if err != nil || data == nil {
		return nil, false, err
	}
	var last answered
	if err := gobs.Decode(data, &last); err != nil {
		return nil, false, err
	}
	switch {
	case seq > last.Seq:
		return nil, false, nil
	case seq < last.Seq:
		return nil, false, ErrStale
	case sha256.Sum256([]byte(request)) != last.Request:
		return nil, false, ErrReused
	}
	return last.Reply, true, nil
}

// Answer makes the request's number and reply part of the transaction: they are
// committed with its writes or not at all. Two copies of a request both write
// the client's key, so at most one of them commits.
func (t *Txn) Answer(client string, seq uint64, request string, reply []byte) error {
	data, err := gobs.Encode(answered{seq, sha256.Sum256([]byte(request)), reply})
	if err != nil {
		return err
	}
	t.Set(requestKey(client), data)
	return nil
}

// ANCHOR_END: once
