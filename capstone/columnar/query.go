package columnar

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/muratcanozdemir/data_structures/capstone/sqldb"
)

// Stats say what the last query did, for tests and the book.
type Stats struct {
	Chunks  int // in the table
	Skipped int // ruled out by min and max, never read
	Matched int // rows that passed every condition
}

type item struct {
	function string
	col      int // -1 for COUNT(*)
}

type plan struct {
	s       sqldb.Select
	items   []item
	names   []string
	grouped bool
	group   []int
	tests   []cond
	order   int // grouped: the item to sort by; otherwise the column, or -1
}

type cond struct {
	col int
	op  string
	v   sqldb.Value
}

func (t *Table) plan(s sqldb.Select) (*plan, error) {
	if s.Table != t.Name {
		return nil, fmt.Errorf("columnar: no table %q", s.Table)
	}
	p := &plan{s: s, order: -1}
	for _, c := range s.Where {
		i, err := t.column(c.Column)
		if err != nil {
			return nil, err
		}
		if err := t.check(i, c.Value); err != nil {
			return nil, err
		}
		p.tests = append(p.tests, cond{i, c.Op, c.Value})
	}
	p.grouped = len(s.GroupBy) > 0
	for _, f := range s.Fields {
		p.grouped = p.grouped || f.Function != ""
	}
	for _, name := range s.GroupBy {
		i, err := t.column(name)
		if err != nil {
			return nil, err
		}
		p.group = append(p.group, i)
	}
	if s.Fields == nil {
		if p.grouped {
			return nil, fmt.Errorf("columnar: SELECT * cannot be grouped")
		}
		for i, c := range t.Columns {
			p.items, p.names = append(p.items, item{col: i}), append(p.names, c.Name)
		}
	}
	for _, f := range s.Fields {
		it := item{function: f.Function, col: -1}
		if f.Column != "" {
			i, err := t.column(f.Column)
			if err != nil {
				return nil, err
			}
			it.col = i
		}
		switch {
		case f.Function == "sum" && t.Columns[it.col].Text:
			return nil, fmt.Errorf("columnar: SUM needs an INT column")
		case f.Function == "" && p.grouped && !slices.Contains(p.group, it.col):
			return nil, fmt.Errorf("columnar: column %q must be in GROUP BY or in an aggregate", f.Column)
		}
		p.items, p.names = append(p.items, it), append(p.names, f.String())
	}
	by := s.OrderBy
	switch {
	case by == nil:
	case p.grouped:
		p.order = slices.IndexFunc(p.items, func(it item) bool {
			if it.function != by.Function {
				return false
			}
			return by.Column == "" || (it.col >= 0 && t.Columns[it.col].Name == by.Column)
		})
		if p.order < 0 {
			return nil, fmt.Errorf("columnar: ORDER BY %s must name something selected", by)
		}
	case by.Function != "":
		return nil, fmt.Errorf("columnar: ORDER BY %s needs a grouped query", by)
	default:
		i, err := t.column(by.Column)
		if err != nil {
			return nil, err
		}
		p.order = i
	}
	return p, nil
}

// Query runs a SELECT and returns what sqldb would, apart from the order of
// rows when the query does not ask for one.
func (t *Table) Query(sql string) (sqldb.Result, error) {
	r, _, err := t.QueryStats(sql)
	return r, err
}

// QueryStats is Query and also says how much work was avoided.
func (t *Table) QueryStats(sql string) (sqldb.Result, Stats, error) {
	s, err := sqldb.ParseSelect(sql)
	if err != nil {
		return sqldb.Result{}, Stats{}, err
	}
	p, err := t.plan(s)
	if err != nil {
		return sqldb.Result{}, Stats{}, err
	}
	t.seal()
	st := Stats{Chunks: len(t.chunks)}
	res := sqldb.Result{Columns: p.names}
	if p.grouped {
		res.Rows, err = t.aggregate(p, &st)
	} else {
		res.Rows, err = t.project(p, &st)
	}
	if err != nil {
		return sqldb.Result{}, st, err
	}
	if s.Limit >= 0 && s.Limit < len(res.Rows) {
		res.Rows = res.Rows[:s.Limit]
	}
	if len(res.Rows) == 0 {
		res.Rows = nil
	}
	return res, st, nil
}

// selection finds the rows of a chunk that pass every condition, or nil, false
// if the zone maps rule the chunk out. The tests are applied in order, so a
// query should name its most selective condition first.
func (p *plan) selection(c *chunk, buf []int32) ([]int32, bool) {
	tests := make([]test, len(p.tests))
	for i, cd := range p.tests {
		var ok bool
		tests[i], ok = c.cols[cd.col].symbolTest(cd.op, cd.v)
		if !ok || !c.cols[cd.col].mayMatch(tests[i]) {
			return nil, false
		}
	}
	sel := buf[:0]
	for i := 0; i < c.n; i++ {
		sel = append(sel, int32(i))
	}
	for i, cd := range p.tests {
		if sel = c.cols[cd.col].filter(tests[i], sel); len(sel) == 0 {
			break
		}
	}
	return sel, true
}

type outRow struct {
	values []sqldb.Value
	key    sqldb.Value
}

func compareValues(a, b sqldb.Value) int {
	if x, ok := a.(int64); ok {
		return cmp.Compare(x, b.(int64))
	}
	return strings.Compare(a.(string), b.(string))
}

// project answers a query without aggregates.
func (t *Table) project(p *plan, st *Stats) ([][]sqldb.Value, error) {
	var rows []outRow
	var sel []int32
	var syms [][]int64
	var keys []int64
	for _, c := range t.chunks {
		var ok bool
		if sel, ok = p.selection(c, sel); !ok {
			st.Skipped++
			continue
		}
		st.Matched += len(sel)
		for len(syms) < len(p.items) {
			syms = append(syms, nil)
		}
		for i, it := range p.items {
			syms[i] = c.cols[it.col].gather(sel, syms[i])
		}
		if p.order >= 0 {
			keys = c.cols[p.order].gather(sel, keys)
		}
		for j := range sel {
			row := outRow{values: make([]sqldb.Value, len(p.items))}
			for i, it := range p.items {
				row.values[i] = c.cols[it.col].value(syms[i][j])
			}
			if p.order >= 0 {
				row.key = c.cols[p.order].value(keys[j])
			}
			rows = append(rows, row)
		}
		// Without an order, rows come as stored and the limit can end the scan.
		if p.order < 0 && p.s.Limit >= 0 && len(rows) >= p.s.Limit {
			break
		}
	}
	if p.order >= 0 {
		slices.SortStableFunc(rows, func(a, b outRow) int {
			if p.s.Desc {
				a, b = b, a
			}
			return compareValues(a.key, b.key)
		})
	}
	out := make([][]sqldb.Value, len(rows))
	for i, r := range rows {
		out[i] = r.values
	}
	return out, nil
}

// An accumulator is one aggregate of one group.
type accumulator struct {
	sum int64 // SUM, or MIN and MAX of an INT column
	set bool
	val string // MIN and MAX of a TEXT column
}

type group struct {
	rows int64
	key  []sqldb.Value // of the GROUP BY columns
	accs []accumulator // for each item
}

type grouper struct {
	p      *plan
	groups []*group
	index  map[string]int
}

// id finds or makes the group of a key.
func (g *grouper) id(key []sqldb.Value) int {
	var b strings.Builder
	for _, v := range key {
		switch v := v.(type) {
		case int64:
			fmt.Fprintf(&b, "i%d,", v)
		case string:
			fmt.Fprintf(&b, "s%d:%s", len(v), v)
		}
	}
	if at, ok := g.index[b.String()]; ok {
		return at
	}
	g.index[b.String()] = len(g.groups)
	g.groups = append(g.groups, &group{key: key, accs: make([]accumulator, len(g.p.items))})
	return len(g.groups) - 1
}

// aggregate answers a query with GROUP BY or an aggregate, one chunk at a time.
func (t *Table) aggregate(p *plan, st *Stats) ([][]sqldb.Value, error) {
	g := &grouper{p: p, index: map[string]int{}}
	if len(p.group) == 0 {
		g.id(nil) // the one group; dropped below if it saw no rows
	}
	var sel []int32
	var ids []int
	var data [][]int64
	for _, c := range t.chunks {
		var ok bool
		if sel, ok = p.selection(c, sel); !ok {
			st.Skipped++
			continue
		}
		st.Matched += len(sel)
		if len(sel) == 0 {
			continue
		}
		ids = g.assign(c, sel, ids[:0])
		for len(data) < len(p.items) {
			data = append(data, nil)
		}
		for i, it := range p.items {
			if it.function == "" || it.function == "count" {
				continue
			}
			if err := g.add(c, i, ids, sel, &data[i]); err != nil {
				return nil, err
			}
		}
		for _, id := range ids {
			g.groups[id].rows++
		}
	}
	var out [][]sqldb.Value
	for i, gr := range g.groups {
		if len(p.group) == 0 && i == 0 && gr.rows == 0 {
			// No rows: one row of counts if that is all that was asked, as in sqldb.
			if slices.ContainsFunc(p.items, func(it item) bool { return it.function != "count" }) {
				continue
			}
		}
		row := make([]sqldb.Value, len(p.items))
		for j, it := range p.items {
			switch it.function {
			case "count":
				row[j] = gr.rows
			case "sum":
				row[j] = gr.accs[j].sum
			case "min", "max":
				if t.Columns[it.col].Text {
					row[j] = gr.accs[j].val
				} else {
					row[j] = gr.accs[j].sum
				}
			default:
				row[j] = gr.key[slices.Index(p.group, it.col)]
			}
		}
		out = append(out, row)
	}
	if p.order >= 0 {
		slices.SortStableFunc(out, func(a, b []sqldb.Value) int {
			if p.s.Desc {
				a, b = b, a
			}
			return compareValues(a[p.order], b[p.order])
		})
	}
	return out, nil
}

// assign gives each selected row its group.
func (g *grouper) assign(c *chunk, sel []int32, ids []int) []int {
	p := g.p
	switch len(p.group) {
	case 0:
		for range sel {
			ids = append(ids, 0)
		}
	case 1:
		// One lookup for each distinct symbol in the chunk, not for each row.
		seg := c.cols[p.group[0]]
		known := map[int64]int{}
		for _, sym := range seg.gather(sel, nil) {
			id, ok := known[sym]
			if !ok {
				id = g.id([]sqldb.Value{seg.value(sym)})
				known[sym] = id
			}
			ids = append(ids, id)
		}
	default:
		cols := make([][]int64, len(p.group))
		for i, col := range p.group {
			cols[i] = c.cols[col].gather(sel, nil)
		}
		for j := range sel {
			key := make([]sqldb.Value, len(p.group))
			for i, col := range p.group {
				key[i] = c.cols[col].value(cols[i][j])
			}
			ids = append(ids, g.id(key))
		}
	}
	return ids
}

// add folds one SUM, MIN or MAX item of a chunk into the groups.
func (g *grouper) add(c *chunk, i int, ids []int, sel []int32, buf *[]int64) error {
	it := g.p.items[i]
	seg := c.cols[it.col]
	*buf = seg.gather(sel, *buf)
	for j, sym := range *buf {
		a := &g.groups[ids[j]].accs[i]
		switch it.function {
		case "sum":
			if (sym > 0 && a.sum > math.MaxInt64-sym) || (sym < 0 && a.sum < math.MinInt64-sym) {
				return fmt.Errorf("columnar: SUM is out of range")
			}
			a.sum += sym
		case "min", "max":
			want := it.function == "min"
			if seg.text {
				v := seg.dict[sym]
				if !a.set || (v < a.val) == want && v != a.val {
					a.val, a.set = v, true
				}
			} else if !a.set || (sym < a.sum) == want && sym != a.sum {
				a.sum, a.set = sym, true
			}
		}
	}
	return nil
}
