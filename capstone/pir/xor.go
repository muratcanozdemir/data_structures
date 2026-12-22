package pir

import (
	"crypto/rand"
	"crypto/subtle"
	"fmt"
)

// ANCHOR: xor

// XORQueries are the two questions that fetch a record from two servers holding
// the same database: a random set of records for one, and the same set with the
// wanted one added or taken away for the other. Each set is a bit per record,
// and each alone is uniformly random.
func XORQueries(n, index int) (a, b []byte, err error) {
	if index < 0 || index >= n {
		return nil, nil, fmt.Errorf("pir: no record %d of %d", index, n)
	}
	a = make([]byte, (n+7)/8)
	rand.Read(a) // never fails
	b = append([]byte{}, a...)
	b[index/8] ^= 1 << (index % 8)
	return a, b, nil
}

// XOR is a server's answer: the records of the set, XORed together.
func (d *Database) XOR(query []byte) ([]byte, error) {
	if len(query) != (d.Len()+7)/8 {
		return nil, fmt.Errorf("pir: a query of %d bytes for %d records", len(query), d.Len())
	}
	queries.Inc("xor")
	answer := make([]byte, d.size)
	for i, record := range d.records {
		// Every record is read, and in the same time whether it is chosen.
		mask := -(query[i/8] >> (i % 8) & 1)
		for j, c := range record {
			answer[j] ^= c & mask
		}
	}
	return answer, nil
}

// XORRecover is the record: everything that is in both sets cancels.
func XORRecover(a, b []byte) ([]byte, error) {
	if len(a) != len(b) {
		return nil, fmt.Errorf("pir: answers of %d and %d bytes", len(a), len(b))
	}
	out := make([]byte, len(a))
	subtle.XORBytes(out, a, b)
	return out, nil
}

// ANCHOR_END: xor
