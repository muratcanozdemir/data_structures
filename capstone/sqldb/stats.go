package sqldb

import (
	"math"

	"github.com/muratcanozdemir/data_structures/capstone/gobs"
	"github.com/muratcanozdemir/data_structures/capstone/sketch"
)

// ANCHOR: stats

// columnStats is what ANALYZE learns about one column, in a fixed amount of
// space however large the table.
type columnStats struct {
	Distinct int64            // estimated by HyperLogLog
	Counts   *sketch.CountMin // how often each value appears
	Min, Max int64            // of an INT column
}

type tableStats struct {
	Rows    int64
	Columns []columnStats
}

func (t executor) analyze(tbl *table) (Result, error) {
	pairs, err := t.Scan(tbl.rowPrefix(), after(tbl.rowPrefix()))
	if err != nil {
		return Result{}, err
	}
	s := tableStats{Rows: int64(len(pairs)), Columns: make([]columnStats, len(tbl.Columns))}
	distinct := make([]sketch.HyperLogLog, len(tbl.Columns))
	for i := range s.Columns {
		s.Columns[i] = columnStats{Counts: sketch.NewCountMin(), Min: math.MaxInt64, Max: math.MinInt64}
		distinct[i] = sketch.NewHyperLogLog()
	}
	for _, p := range pairs {
		var r row
		if err := gobs.Decode(p.Value, &r); err != nil {
			return Result{}, err
		}
		for i, v := range r {
			item := encodeKey(v)
			distinct[i].Add(item)
			s.Columns[i].Counts.Add(item)
			if n, ok := v.(int64); ok {
				s.Columns[i].Min, s.Columns[i].Max = min(s.Columns[i].Min, n), max(s.Columns[i].Max, n)
			}
		}
	}
	for i := range s.Columns {
		s.Columns[i].Distinct = min(int64(distinct[i].Count()), s.Rows)
	}
	t.Set("s/"+tbl.Name, encode(s))
	return Result{Affected: len(pairs)}, nil
}

// ANCHOR_END: stats

// stats returns what was last learned about a table, or nil. It may be out of
// date, which can make a plan slow but never wrong.
func (t executor) stats(tbl *table) (*tableStats, error) {
	data, err := t.Get("s/" + tbl.Name)
	if err != nil || data == nil {
		return nil, err
	}
	s := &tableStats{}
	if err := gobs.Decode(data, s); err != nil {
		return nil, err
	}
	return s, nil
}

// What is assumed of a table that was never analyzed.
const (
	assumedRows     = 1000
	assumedDistinct = 10  // of a column that is not the primary key
	assumedRange    = 0.2 // of the rows, for a condition with < or >
)

func rowCount(s *tableStats) float64 {
	if s == nil {
		return assumedRows
	}
	return max(1, float64(s.Rows))
}

// distinct estimates how many different values a column holds.
func distinct(tbl *table, s *tableStats, column int) float64 {
	switch {
	case tbl.Columns[column].Name == tbl.Primary:
		return rowCount(s)
	case s == nil:
		return assumedDistinct
	}
	return max(1, float64(s.Columns[column].Distinct))
}

// selectivity estimates what fraction of the rows meets every condition on one
// column.
func selectivity(tbl *table, s *tableStats, column int, where []condition) float64 {
	name := tbl.Columns[column].Name
	low, high := int64(math.MinInt64), int64(math.MaxInt64)
	ranged := false
	for _, c := range where {
		if c.column != name {
			continue
		}
		n, _ := c.value.(int64)
		switch c.op {
		case "=":
			switch {
			case name == tbl.Primary:
				return 1 / rowCount(s)
			case s == nil:
				return 1.0 / assumedDistinct
			}
			// At least one, so that no estimate is of nothing at all.
			return max(1, float64(s.Columns[column].Counts.Estimate(encodeKey(c.value)))) / rowCount(s)
		case ">", ">=":
			if c.op == ">" && n < math.MaxInt64 {
				n++
			}
			low, ranged = max(low, n), true
		case "<", "<=":
			if c.op == "<" && n > math.MinInt64 {
				n--
			}
			high, ranged = min(high, n), true
		}
	}
	switch {
	case !ranged:
		return 1
	case s == nil || tbl.Columns[column].Text || s.Columns[column].Min > s.Columns[column].Max:
		return assumedRange
	}
	// Take the values to be spread evenly between the least and the greatest.
	least, most := s.Columns[column].Min, s.Columns[column].Max
	low, high = max(low, least), min(high, most)
	if low > high {
		return 1 / rowCount(s)
	}
	return (float64(high) - float64(low) + 1) / (float64(most) - float64(least) + 1)
}
