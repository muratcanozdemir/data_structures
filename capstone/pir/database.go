package pir

import (
	"errors"
	"fmt"
	"math"
)

// Database is records of one size.
type Database struct {
	records [][]byte
	size    int
}

// NewDatabase makes a database. The records must be of one length, or the
// length of an answer would tell which was asked for.
func NewDatabase(records [][]byte) (*Database, error) {
	if len(records) == 0 || len(records[0]) == 0 {
		return nil, errors.New("pir: no records")
	}
	for i, r := range records {
		if len(r) != len(records[0]) {
			return nil, fmt.Errorf("pir: record %d is %d bytes, and the first %d", i, len(r), len(records[0]))
		}
	}
	return &Database{records, len(records[0])}, nil
}

// Len is the number of records, and Size the bytes of each.
func (d *Database) Len() int  { return len(d.records) }
func (d *Database) Size() int { return d.size }

// grid lays n records out in rows and columns, as near square as may be.
func grid(n int) (rows, cols int) {
	cols = int(math.Ceil(math.Sqrt(float64(n))))
	return (n + cols - 1) / cols, cols
}
