package pir

import (
	"errors"
	"fmt"

	"github.com/muratcanozdemir/data_structures/capstone/bfv"
)

// Default holds 4096 bytes in a plaintext.
var Default = bfv.Params{N: 2048, T: 1 << 16, LogQ: 58}

// Query asks one server for a record: for each row and each column an
// encryption of 1 for the wanted one and of 0 for the rest.
type Query struct{ Rows, Cols []bfv.Ciphertext }

// Client asks. It holds the key.
type Client struct {
	scheme     *bfv.Scheme
	sk         bfv.SecretKey
	pk         bfv.PublicKey
	n, size    int
	rows, cols int
}

// NewClient makes a client of a database of n records of size bytes.
func NewClient(params bfv.Params, n, size int) (*Client, error) {
	s, err := bfv.New(params)
	if err != nil {
		return nil, err
	}
	if params.T != 1<<16 {
		return nil, errors.New("pir: records are packed two bytes to a coefficient, so t must be 65536")
	}
	if n < 1 || size < 1 || size > 2*params.N {
		return nil, fmt.Errorf("pir: %d records of %d bytes; a record has at most %d", n, size, 2*params.N)
	}
	c := &Client{scheme: s, n: n, size: size}
	c.rows, c.cols = grid(n)
	c.sk, c.pk, _ = s.Keys()
	return c, nil
}

// Scheme is what the server needs to compute on a query: only the parameters.
func (c *Client) Scheme() *bfv.Scheme { return c.scheme }

// ANCHOR: query

// Query asks for a record.
func (c *Client) Query(index int) (Query, error) {
	if index < 0 || index >= c.n {
		return Query{}, fmt.Errorf("pir: no record %d of %d", index, c.n)
	}
	one, _ := c.scheme.Coefficients([]uint64{1}) // it fits
	zero, _ := c.scheme.Coefficients(nil)
	selector := func(n, wanted int) []bfv.Ciphertext {
		out := make([]bfv.Ciphertext, n)
		for i := range out {
			pt := zero
			if i == wanted {
				pt = one
			}
			out[i] = c.scheme.Encrypt(c.pk, pt)
		}
		return out
	}
	return Query{selector(c.rows, index/c.cols), selector(c.cols, index%c.cols)}, nil
}

// ANCHOR_END: query

// pack puts two bytes in each coefficient of a plaintext.
func pack(s *bfv.Scheme, record []byte) (bfv.Plaintext, error) {
	values := make([]uint64, (len(record)+1)/2)
	for i, c := range record {
		values[i/2] |= uint64(c) << (8 * (i % 2))
	}
	return s.Coefficients(values)
}

// sum is the sum of each selector times its plaintext.
func sum(s *bfv.Scheme, selectors []bfv.Ciphertext, plain func(int) bfv.Plaintext) bfv.Ciphertext {
	total := s.MulPlain(selectors[0], plain(0))
	for i := 1; i < len(selectors); i++ {
		total = s.Add(total, s.MulPlain(selectors[i], plain(i)))
	}
	return total
}

// ANCHOR: answer

// Answer computes on a query without reading it. First, in each column, the sum
// of each record times its row's selector: an encryption of the record in the
// wanted row. Then, of those, the wanted column. Its ciphertexts cannot be
// multiplied by plaintext selectors as they are, so each is cut into digits
// that are plaintexts, and the column's selectors are applied to each digit.
func (d *Database) Answer(s *bfv.Scheme, q Query) ([]bfv.Ciphertext, error) {
	rows, cols := grid(d.Len())
	if len(q.Rows) != rows || len(q.Cols) != cols {
		return nil, fmt.Errorf("pir: a query of %d by %d for %d records", len(q.Rows), len(q.Cols), d.Len())
	}
	packed := make([]bfv.Plaintext, rows*cols)
	empty, _ := s.Coefficients(nil)
	for i := range packed {
		packed[i] = empty // the grid may have more places than records
		if i < d.Len() {
			var err error
			if packed[i], err = pack(s, d.records[i]); err != nil {
				return nil, err
			}
		}
	}
	queries.Inc("encrypted")
	digits := make([][]bfv.Plaintext, cols)
	for c := range cols {
		column := sum(s, q.Rows, func(r int) bfv.Plaintext { return packed[r*cols+c] })
		var err error
		if digits[c], err = s.Split(column); err != nil {
			return nil, err
		}
	}
	answer := make([]bfv.Ciphertext, len(digits[0]))
	for k := range answer {
		answer[k] = sum(s, q.Cols, func(c int) bfv.Plaintext { return digits[c][k] })
	}
	return answer, nil
}

// ANCHOR_END: answer

// ANCHOR: recover

// Recover decrypts twice: the answer gives the digits of a ciphertext, and that
// ciphertext gives the record.
func (c *Client) Recover(answer []bfv.Ciphertext) ([]byte, error) {
	digits := make([]bfv.Plaintext, len(answer))
	for i, ct := range answer {
		digits[i] = c.scheme.Decrypt(c.sk, ct)
	}
	inner, err := c.scheme.Join(digits)
	if err != nil {
		return nil, err
	}
	pt := c.scheme.Decrypt(c.sk, inner)
	record := make([]byte, c.size)
	for i := range record {
		record[i] = byte(pt[i/2] >> (8 * (i % 2)))
	}
	return record, nil
}

// ANCHOR_END: recover
