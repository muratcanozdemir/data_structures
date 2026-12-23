// Package columnar is an analytics engine that stores each column apart. A
// table is cut into chunks of rows; in each chunk a column is a dictionary
// and run-length encoded segment (see segment). A query reads only the
// columns it names, skips chunks whose min and max rule them out, and filters
// and aggregates a chunk at a time over arrays of integers. It speaks the
// SELECT dialect of package sqldb, without joins.
package columnar

import (
	"fmt"
	"slices"
	"strings"

	"github.com/muratcanozdemir/data_structures/capstone/sqldb"
)

// ChunkRows is how many rows a chunk holds, unless a table says otherwise.
const ChunkRows = 4096

// A Column is a name and a type, INT (int64) or TEXT (string).
type Column struct {
	Name string
	Text bool
}

type chunk struct {
	n    int
	cols []*segment
}

// A Table is append-only. It is not safe for concurrent use.
type Table struct {
	Name    string
	Columns []Column
	// ChunkRows is how many rows go in a chunk. Change it only while empty.
	ChunkRows int

	chunks  []*chunk
	pending [][]sqldb.Value // by column, rows not yet in a chunk
	rows    int
}

// NewTable makes an empty table.
func NewTable(name string, columns ...Column) (*Table, error) {
	seen := map[string]bool{}
	for _, c := range columns {
		if c.Name == "" || seen[c.Name] {
			return nil, fmt.Errorf("columnar: bad or repeated column name %q", c.Name)
		}
		seen[c.Name] = true
	}
	if len(columns) == 0 {
		return nil, fmt.Errorf("columnar: a table needs a column")
	}
	return &Table{Name: name, Columns: columns, ChunkRows: ChunkRows, pending: make([][]sqldb.Value, len(columns))}, nil
}

// Rows is how many rows the table holds.
func (t *Table) Rows() int { return t.rows }

// Insert appends a row of int64 and string values.
func (t *Table) Insert(values ...sqldb.Value) error {
	if len(values) != len(t.Columns) {
		return fmt.Errorf("columnar: %d values for %d columns", len(values), len(t.Columns))
	}
	for i, v := range values {
		if err := t.check(i, v); err != nil {
			return err
		}
	}
	for i, v := range values {
		t.pending[i] = append(t.pending[i], v)
	}
	t.rows++
	if len(t.pending[0]) >= t.ChunkRows {
		t.seal()
	}
	return nil
}

func (t *Table) check(col int, v sqldb.Value) error {
	switch v.(type) {
	case int64:
		if !t.Columns[col].Text {
			return nil
		}
	case string:
		if t.Columns[col].Text {
			return nil
		}
	}
	return fmt.Errorf("columnar: %v does not fit column %s", v, t.Columns[col].Name)
}

// seal turns the pending rows into a chunk.
func (t *Table) seal() {
	n := len(t.pending[0])
	if n == 0 {
		return
	}
	c := &chunk{n: n}
	for i, col := range t.Columns {
		if col.Text {
			text := make([]string, n)
			for r, v := range t.pending[i] {
				text[r] = v.(string)
			}
			c.cols = append(c.cols, encodeText(text))
		} else {
			ints := make([]int64, n)
			for r, v := range t.pending[i] {
				ints[r] = v.(int64)
			}
			c.cols = append(c.cols, encodeInts(ints))
		}
		t.pending[i] = t.pending[i][:0]
	}
	t.chunks = append(t.chunks, c)
}

// Flush seals the rows not yet in a chunk, which a query does too.
func (t *Table) Flush() { t.seal() }

// Size is roughly the bytes the table takes encoded, and what it would take
// with every value stored as it is (8 bytes for an integer, the length and a
// 16-byte header for a string).
func (t *Table) Size() (encoded, plain int) {
	t.seal()
	for _, c := range t.chunks {
		for i, s := range c.cols {
			encoded += s.size()
			if !t.Columns[i].Text {
				plain += 8 * c.n
				continue
			}
			for r := 0; r < c.n; r++ {
				plain += 16 + len(s.dict[s.at(r)])
			}
		}
	}
	return encoded, plain
}

func (t *Table) column(name string) (int, error) {
	bare := strings.TrimPrefix(name, t.Name+".") // a query may name the table too
	i := slices.IndexFunc(t.Columns, func(c Column) bool { return c.Name == bare })
	if i < 0 {
		return 0, fmt.Errorf("columnar: no column %q in %s", name, t.Name)
	}
	return i, nil
}
