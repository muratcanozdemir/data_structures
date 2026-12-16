package sqldb

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strings"
)

// tuple is one row from each table joined so far.
type tuple []row

func (t tuple) at(r ref) Value { return t[r.table][r.column] }

// run produces the rows of a plan.
func (t executor) run(q *query, p *plan) ([]tuple, error) {
	if p.kind == scanNode {
		rows, err := t.find(q.tables[p.table], q.where[p.table], p.access)
		if err != nil {
			return nil, err
		}
		out := make([]tuple, len(rows))
		for i, r := range rows {
			out[i] = make(tuple, len(q.tables))
			out[i][p.table] = r
		}
		return out, nil
	}
	left, err := t.run(q, p.left)
	if err != nil {
		return nil, err
	}
	var out []tuple
	// pair joins a tuple with a row of rows, if they agree on the rest of ON.
	pair := func(a tuple, b tuple) {
		joined := slices.Clone(a)
		for i, r := range b {
			if r != nil {
				joined[i] = r
			}
		}
		for _, e := range p.on {
			if Compare(joined.at(e.left), joined.at(e.right)) != 0 {
				return
			}
		}
		out = append(out, joined)
	}
	key := p.on[0]
	if p.kind == lookupJoin {
		tbl := q.tables[p.table]
		for _, a := range left {
			lookup := condition{tbl.Columns[key.right.column].Name, "=", a.at(key.left)}
			rows, err := t.find(tbl, append([]condition{lookup}, q.where[p.table]...), p.access)
			if err != nil {
				return nil, err
			}
			for _, r := range rows {
				b := make(tuple, len(q.tables))
				b[p.table] = r
				pair(a, b)
			}
		}
		return out, nil
	}
	right, err := t.run(q, p.right)
	if err != nil {
		return nil, err
	}
	if p.kind == hashJoin {
		buckets := map[Value][]tuple{}
		for _, b := range right {
			buckets[b.at(key.right)] = append(buckets[b.at(key.right)], b)
		}
		for _, a := range left {
			for _, b := range buckets[a.at(key.left)] {
				pair(a, b)
			}
		}
		return out, nil
	}
	merge(left, right, key, pair)
	return out, nil
}

// ANCHOR: merge

// merge calls pair for every two tuples with equal keys, walking both sides
// once in order of the key.
func merge(left, right []tuple, key edge, pair func(a, b tuple)) {
	// Sorting what is already sorted costs next to nothing.
	slices.SortStableFunc(left, func(a, b tuple) int { return Compare(a.at(key.left), b.at(key.left)) })
	slices.SortStableFunc(right, func(a, b tuple) int { return Compare(a.at(key.right), b.at(key.right)) })
	for i, j := 0, 0; i < len(left) && j < len(right); {
		switch order := Compare(left[i].at(key.left), right[j].at(key.right)); {
		case order < 0:
			i++
		case order > 0:
			j++
		default:
			end := j
			for end < len(right) && Compare(left[i].at(key.left), right[end].at(key.right)) == 0 {
				end++
			}
			for ; i < len(left) && Compare(left[i].at(key.left), right[j].at(key.right)) == 0; i++ {
				for _, b := range right[j:end] {
					pair(left[i], b)
				}
			}
			j = end
		}
	}
}

// ANCHOR_END: merge

func (t executor) selectRows(first *table, s statement) (Result, error) {
	q := &query{tables: []*table{first}}
	if len(s.joins) >= maxTables {
		return Result{}, fmt.Errorf("at most %d tables can be joined", maxTables)
	}
	for _, j := range s.joins {
		tbl, err := t.table(j.table)
		if err != nil {
			return Result{}, err
		}
		if slices.ContainsFunc(q.tables, func(o *table) bool { return o.Name == tbl.Name }) {
			return Result{}, fmt.Errorf("joining a table with itself is not supported")
		}
		q.tables = append(q.tables, tbl)
		for _, on := range j.on {
			a, errA := resolve(q.tables, on[0])
			b, errB := resolve(q.tables, on[1])
			if err := cmp.Or(errA, errB); err != nil {
				return Result{}, err
			}
			if a.table == b.table {
				return Result{}, fmt.Errorf("ON must compare two tables")
			}
			if q.tables[a.table].Columns[a.column].Text != q.tables[b.table].Columns[b.column].Text {
				return Result{}, fmt.Errorf("ON compares different types")
			}
			q.edges = append(q.edges, edge{a, b})
		}
	}
	for _, tbl := range q.tables {
		stats, err := t.stats(tbl)
		if err != nil {
			return Result{}, err
		}
		q.stats = append(q.stats, stats)
	}
	// Push each condition down to the table it names.
	q.where = make([][]condition, len(q.tables))
	for _, c := range s.where {
		r, err := resolve(q.tables, c.column)
		if err != nil {
			return Result{}, err
		}
		tbl := q.tables[r.table]
		c.column = tbl.Columns[r.column].Name
		if err := tbl.check(c.column, c.value); err != nil {
			return Result{}, err
		}
		q.where[r.table] = append(q.where[r.table], c)
	}
	out, err := q.shape(s)
	if err != nil {
		return Result{}, err
	}
	p, err := q.optimize(out.order)
	if err != nil {
		return Result{}, err
	}
	result := Result{Columns: out.columns, Plan: out.describe(q, s, p)}
	if s.explain {
		return explained(result), nil
	}
	joined, err := t.run(q, p)
	if err != nil {
		return Result{}, err
	}
	if out.order != nil && (s.desc || !sortedBy(p, *out.order)) {
		slices.SortStableFunc(joined, func(a, b tuple) int {
			if s.desc {
				a, b = b, a
			}
			return Compare(a.at(*out.order), b.at(*out.order))
		})
	}
	if out.grouped {
		if result.Rows, err = out.aggregate(joined); err != nil {
			return Result{}, err
		}
		if out.sortOutput >= 0 {
			slices.SortStableFunc(result.Rows, func(a, b []Value) int {
				if s.desc {
					a, b = b, a
				}
				return Compare(a[out.sortOutput], b[out.sortOutput])
			})
		}
	} else {
		for _, row := range joined {
			values := make([]Value, len(out.items))
			for i, item := range out.items {
				values[i] = row.at(item.ref)
			}
			result.Rows = append(result.Rows, values)
		}
	}
	if s.limit >= 0 && s.limit < len(result.Rows) {
		result.Rows = result.Rows[:s.limit]
	}
	if len(result.Rows) == 0 {
		result.Rows = nil
	}
	return result, nil
}

// explained replaces the columns with the plan, for EXPLAIN.
func explained(r Result) Result {
	out := Result{Columns: []string{"plan"}, Plan: r.Plan}
	for _, step := range r.Plan {
		out.Rows = append(out.Rows, []Value{step})
	}
	return out
}

// item is one thing selected: a column, or an aggregate over a group.
type item struct {
	function string // "", "count", "sum", "min" or "max"
	ref      ref    // not used by count
}

// output is what a SELECT does with the joined rows.
type output struct {
	columns    []string
	items      []item
	grouped    bool
	group      []ref
	order      *ref // the joined rows must ascend by this
	sortOutput int  // or else the grouped rows by this column; -1 for neither
}

// shape works out the columns of a result, before any row is read.
func (q *query) shape(s statement) (output, error) {
	out := output{sortOutput: -1, grouped: len(s.groupBy) > 0}
	for _, f := range s.fields {
		out.grouped = out.grouped || f.function != ""
	}
	for _, name := range s.groupBy {
		r, err := resolve(q.tables, name)
		if err != nil {
			return out, err
		}
		out.group = append(out.group, r)
	}
	if s.fields == nil {
		if out.grouped {
			return out, fmt.Errorf("SELECT * cannot be grouped")
		}
		for t, tbl := range q.tables {
			for c, column := range tbl.Columns {
				out.columns, out.items = append(out.columns, column.Name), append(out.items, item{ref: ref{t, c}})
			}
		}
	}
	for _, f := range s.fields {
		it := item{function: f.function}
		if f.column != "" {
			r, err := resolve(q.tables, f.column)
			if err != nil {
				return out, err
			}
			it.ref = r
		}
		switch {
		case f.function == "sum" && q.tables[it.ref.table].Columns[it.ref.column].Text:
			return out, fmt.Errorf("SUM needs an INT column")
		case f.function == "" && out.grouped && !slices.Contains(out.group, it.ref):
			return out, fmt.Errorf("column %q must be in GROUP BY or in an aggregate", f.column)
		}
		out.columns, out.items = append(out.columns, f.String()), append(out.items, it)
	}
	if s.orderBy == nil {
		return out, nil
	}
	if out.grouped {
		// By something selected, after grouping.
		for i, it := range out.items {
			if it.function != s.orderBy.function {
				continue
			}
			if s.orderBy.column != "" {
				if r, err := resolve(q.tables, s.orderBy.column); err != nil || r != it.ref {
					continue
				}
			}
			out.sortOutput = i
			return out, nil
		}
		return out, fmt.Errorf("ORDER BY %s must name something selected", s.orderBy)
	}
	if s.orderBy.function != "" {
		return out, fmt.Errorf("ORDER BY %s needs a grouped query", s.orderBy)
	}
	r, err := resolve(q.tables, s.orderBy.column)
	out.order = &r
	return out, err
}

// describe is the whole plan: what is done to the joined rows, above how they
// are found.
func (o output) describe(q *query, s statement, p *plan) []string {
	var steps []string
	if o.sortOutput >= 0 || (o.order != nil && (s.desc || !sortedBy(p, *o.order))) {
		steps = append(steps, "sort by "+s.orderBy.String())
	}
	if o.grouped {
		var by []string
		for _, r := range o.group {
			by = append(by, q.name(r))
		}
		if by == nil {
			steps = append(steps, "aggregate")
		} else {
			steps = append(steps, "group by "+strings.Join(by, ", "))
		}
	}
	return q.explain(p, 0, steps)
}

// aggregate makes one row for each group, in the order the groups first appear.
func (o output) aggregate(joined []tuple) ([][]Value, error) {
	var rows [][]Value
	groups := map[string]int{}
	for _, t := range joined {
		var key strings.Builder
		for _, r := range o.group {
			key.WriteString(encodeKey(t.at(r)))
		}
		at, seen := groups[key.String()]
		if !seen {
			at, groups[key.String()] = len(rows), len(rows)
			values := make([]Value, len(o.items))
			for i, it := range o.items {
				switch it.function {
				case "count", "sum":
					values[i] = int64(0)
				default:
					values[i] = t.at(it.ref)
				}
			}
			rows = append(rows, values)
		}
		for i, it := range o.items {
			switch it.function {
			case "count":
				rows[at][i] = rows[at][i].(int64) + 1
			case "sum":
				sum, v := rows[at][i].(int64), t.at(it.ref).(int64)
				if (v > 0 && sum > math.MaxInt64-v) || (v < 0 && sum < math.MinInt64-v) {
					return nil, fmt.Errorf("SUM is out of range")
				}
				rows[at][i] = sum + v
			case "min":
				if v := t.at(it.ref); Compare(v, rows[at][i]) < 0 {
					rows[at][i] = v
				}
			case "max":
				if v := t.at(it.ref); Compare(v, rows[at][i]) > 0 {
					rows[at][i] = v
				}
			}
		}
	}
	// With no GROUP BY there is one group even of no rows, if all it asks is
	// how many there are. There is no NULL to give for the others.
	if rows == nil && o.group == nil && !slices.ContainsFunc(o.items, func(it item) bool { return it.function != "count" }) {
		row := make([]Value, len(o.items))
		for i := range row {
			row[i] = int64(0)
		}
		rows = [][]Value{row}
	}
	return rows, nil
}
