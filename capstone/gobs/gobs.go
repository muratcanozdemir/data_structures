// Package gobs encodes values to bytes and back with encoding/gob. Every
// package that keeps a value in a log, a snapshot or a message body used to
// carry its own copy of these two functions.
package gobs

import (
	"bytes"
	"encoding/gob"
)

// Encode returns the gob encoding of value.
func Encode(value any) ([]byte, error) {
	var buffer bytes.Buffer
	if err := gob.NewEncoder(&buffer).Encode(value); err != nil {
		return nil, err
	}
	return buffer.Bytes(), nil
}

// Decode fills into, a pointer, from data that Encode produced.
func Decode(data []byte, into any) error {
	return gob.NewDecoder(bytes.NewReader(data)).Decode(into)
}
