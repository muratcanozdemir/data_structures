package record

import (
	"bytes"
	"testing"
)

// FuzzParse checks that whatever a log holds, what is read from it is exactly
// what stands at its start.
func FuzzParse(f *testing.F) {
	whole := append(Encode([]byte("first")), Encode([]byte("second"))...)
	f.Add(whole)
	f.Add(whole[:len(whole)-3])
	f.Add(append(Encode([]byte("x")), make([]byte, 32)...))
	f.Fuzz(func(t *testing.T, data []byte) {
		records, offset, _ := parse(data)
		var read []byte
		for _, payload := range records {
			read = append(read, Encode(payload)...)
		}
		if offset > len(data) || !bytes.Equal(read, data[:offset]) {
			t.Fatalf("%d records do not make up the first %d bytes", len(records), offset)
		}
		parseOld(data)
		Unseal(data)
	})
}
