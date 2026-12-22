package sqldb

import (
	"fmt"
	"math"
	"math/bits"
	"slices"
	"strings"
)

const maxTables = 8 // the search for a join order grows as 3 to this power

// The cost of a plan is roughly the rows it reads. These weigh the rest.
const (
	seekCost   = 4   // to find a place by key, before anything is read there
	indexCost  = 3   // per row found through an index: the entry, then the row
	outputCost = 0.1 // per row a join produces
	sortCost   = 0.2 // per row and doubling of rows
)

// ref is a column of one of the tables in a query.
type ref struct{ table, column int }

// edge is a condition "left = right" between two tables.
type edge struct{ left, right ref }

type query struct {
	tables []*table
	stats  []*tableStats
	where  [][]condition // by table
	edges  []edge
}

// access is a way to read the rows of one table.
type access struct {
	how    byte // 'f'ull scan, 'p'rimary key range, 'i'ndex
	column int  // whose order the rows come in
}

const (
	scanNode = iota
	lookupJoin
	hashJoin
	mergeJoin
)

type plan struct {
	kind        int
	tables      uint // a bit for each table it covers
	left, right *plan
	table       int // scanNode, and the inner table of a lookupJoin
	access      access
	on          []edge // left side in left, right in right; the first is the key
	rows, cost  float64
	order       []ref // columns the output ascends by, all equal to each other
}

func (q *query) name(r ref) string {
	return q.tables[r.table].Name + "." + q.tables[r.table].Columns[r.column].Name
}

// filtered estimates how many rows of a table meet its conditions.
func (q *query) filtered(t int) float64 {
	tbl, s := q.tables[t], q.stats[t]
	rows := rowCount(s)
	for column := range tbl.Columns {
		rows *= selectivity(tbl, s, column, q.where[t])
	}
	return rows
}

// cardinality estimates the rows of a join of some tables. It depends only on
// which tables they are, not on the order they are joined in.
func (q *query) cardinality(tables uint) float64 {
	rows := 1.0
	for t := range q.tables {
		if tables&(1<<t) != 0 {
			rows *= q.filtered(t)
		}
	}
	for _, e := range q.edges {
		if tables&(1<<e.left.table) != 0 && tables&(1<<e.right.table) != 0 {
			rows /= max(distinct(q.tables[e.left.table], q.stats[e.left.table], e.left.column),
				distinct(q.tables[e.right.table], q.stats[e.right.table], e.right.column))
		}
	}
	return rows
}

// accesses lists the ways to read a table and what each costs. With lookup, a
// column the rows must equal a value of, it is the cost of one such search.
func accesses(tbl *table, s *tableStats, where []condition, lookup int) (ways []access, costs []float64) {
	rows, primary := rowCount(s), tbl.position(tbl.Primary)
	matched := func(column int) (float64, bool) {
		if column == lookup {
			return rows / distinct(tbl, s, column), true
		}
		name := tbl.Columns[column].Name
		if !slices.ContainsFunc(where, func(c condition) bool { return c.column == name }) {
			return 0, false
		}
		return rows * selectivity(tbl, s, column, where), true
	}
	full := access{'f', primary}
	if n, ok := matched(primary); ok {
		ways, costs = append(ways, access{'p', primary}), append(costs, seekCost+n)
	} else {
		ways, costs = append(ways, full), append(costs, rows)
	}
	for _, name := range tbl.Indexes {
		column := tbl.position(name)
		if n, ok := matched(column); ok {
			ways, costs = append(ways, access{'i', column}), append(costs, seekCost+indexCost*n)
		}
	}
	// An index can cost more than reading everything.
	if ways[0].how != 'f' {
		ways, costs = append(ways, full), append(costs, rows)
	}
	return ways, costs
}

// cheapest is the access to use when the order of the rows does not matter.
func cheapest(tbl *table, s *tableStats, where []condition, lookup int) (access, float64) {
	ways, costs := accesses(tbl, s, where, lookup)
	best := 0
	for i := range costs {
		if costs[i] < costs[best] {
			best = i
		}
	}
	return ways[best], costs[best]
}

func sorting(rows float64) float64 { return sortCost * rows * math.Log2(rows+2) }

func sortedBy(p *plan, r ref) bool { return slices.Contains(p.order, r) }

// ANCHOR: join

// joins offers every way to join two plans for separate sets of tables.
func (q *query) joins(left, right *plan, offer func(*plan)) {
	var on []edge
	for _, e := range q.edges {
		switch {
		case left.tables&(1<<e.left.table) != 0 && right.tables&(1<<e.right.table) != 0:
			on = append(on, e)
		case left.tables&(1<<e.right.table) != 0 && right.tables&(1<<e.left.table) != 0:
			on = append(on, edge{e.right, e.left})
		}
	}
	if on == nil {
		return // a cross product, which no query here needs
	}
	tables := left.tables | right.tables
	rows := q.cardinality(tables)
	output := outputCost * rows
	for i := range on {
		// The key comes first; the others are checked on each pair.
		keyed := slices.Clone(on)
		keyed[0], keyed[i] = keyed[i], keyed[0]
		key := keyed[0]

		// Look up each row on the left in a table on the right.
		if right.kind == scanNode {
			t := right.table
			way, each := cheapest(q.tables[t], q.stats[t], q.where[t], key.right.column)
			offer(&plan{kind: lookupJoin, tables: tables, left: left, table: t, access: way, on: keyed,
				rows: rows, cost: left.cost + left.rows*each + output, order: left.order})
		}
		// Hash the right side and probe it with the left, whose order stays.
		offer(&plan{kind: hashJoin, tables: tables, left: left, right: right, on: keyed, rows: rows,
			cost: left.cost + right.cost + left.rows + 2*right.rows + output, order: left.order})
		// Merge the two in order of the key, sorting whichever is not already.
		cost := left.cost + right.cost + left.rows + right.rows + output
		if !sortedBy(left, key.left) {
			cost += sorting(left.rows)
		}
		if !sortedBy(right, key.right) {
			cost += sorting(right.rows)
		}
		offer(&plan{kind: mergeJoin, tables: tables, left: left, right: right, on: keyed, rows: rows,
			cost: cost, order: []ref{key.left, key.right}})
	}
}

// ANCHOR_END: join

// ANCHOR: search

// optimize finds the cheapest plan by dynamic programming: the best ways to
// join each set of tables are built from the best ways to join its parts. A
// dearer plan is kept too if its rows come in an order that might save a sort.
func (q *query) optimize(orderBy *ref) (*plan, error) {
	all := uint(1)<<len(q.tables) - 1
	best := make([][]*plan, all+1)
	offer := func(p *plan) {
		covers := func(a, b *plan) bool { // a is at least as good as b
			return a.cost <= b.cost && !slices.ContainsFunc(b.order, func(r ref) bool { return !sortedBy(a, r) })
		}
		if slices.ContainsFunc(best[p.tables], func(kept *plan) bool { return covers(kept, p) }) {
			return
		}
		best[p.tables] = append(slices.DeleteFunc(best[p.tables], func(kept *plan) bool { return covers(p, kept) }), p)
	}
	for t, tbl := range q.tables {
		ways, costs := accesses(tbl, q.stats[t], q.where[t], -1)
		for i, way := range ways {
			offer(&plan{kind: scanNode, tables: 1 << t, table: t, access: way,
				rows: q.filtered(t), cost: costs[i], order: []ref{{t, way.column}}})
		}
	}
	for set := uint(1); set <= all; set++ {
		if bits.OnesCount(set) < 2 {
			continue
		}
		// Every split in two, earlier tables first so that ties go to them.
		for left := set & -set; left < set; left = (left - set) & set {
			for _, l := range best[left] {
				for _, r := range best[set^left] {
					q.joins(l, r, offer)
				}
			}
		}
	}
	var chosen *plan
	total := math.Inf(1)
	for _, p := range best[all] {
		cost := p.cost
		if orderBy != nil && !sortedBy(p, *orderBy) {
			cost += sorting(p.rows)
		}
		if cost < total {
			chosen, total = p, cost
		}
	}
	if chosen == nil {
		return nil, fmt.Errorf("the tables are not all connected by ON")
	}
	return chosen, nil
}

// ANCHOR_END: search

// describeAccess names a way of reading a table.
func describeAccess(tbl *table, way access, where []condition, lookup int) string {
	switch way.how {
	case 'p':
		if lookup == way.column || slices.ContainsFunc(where, func(c condition) bool {
			return c.column == tbl.Primary && c.op == "="
		}) {
			return "primary key lookup on " + tbl.Name
		}
		return "primary key range on " + tbl.Name
	case 'i':
		return "index " + tbl.Columns[way.column].Name + " on " + tbl.Name
	}
	return "full scan of " + tbl.Name
}

// explain lists the plan, each step above the ones that feed it.
func (q *query) explain(p *plan, depth int, out []string) []string {
	var line strings.Builder
	line.WriteString(strings.Repeat("  ", depth))
	switch p.kind {
	case scanNode:
		line.WriteString(describeAccess(q.tables[p.table], p.access, q.where[p.table], -1))
	case lookupJoin:
		line.WriteString("nested loop join")
	case hashJoin:
		line.WriteString("hash join")
	case mergeJoin:
		line.WriteString("merge join")
	}
	for i, e := range p.on {
		line.WriteString([]string{" on ", " and "}[min(i, 1)] + q.name(e.left) + " = " + q.name(e.right))
	}
	out = append(out, fmt.Sprintf("%s (rows=%.0f cost=%.0f)", line.String(), p.rows, p.cost))
	if p.left != nil {
		out = q.explain(p.left, depth+1, out)
	}
	switch {
	case p.kind == lookupJoin:
		t := p.table
		out = append(out, strings.Repeat("  ", depth+1)+
			describeAccess(q.tables[t], p.access, q.where[t], p.on[0].right.column))
	case p.right != nil:
		out = q.explain(p.right, depth+1, out)
	}
	return out
}
