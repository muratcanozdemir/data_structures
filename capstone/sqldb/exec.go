package sqldb

import (
	"bytes"
	"cmp"
	"encoding/binary"
	"encoding/gob"
	"fmt"
	"slices"
	"strings"

	"github.com/muratcanozdemir/data_structures/capstone/bptree"
)

// Keys in the store:
//
//	c/<table>                        table definition
//	r/<table>/<primary key>          row
//	i/<table>/<column>/<value><pk>   index entry, holding the primary key
//
// Values are encoded so that their byte order matches their natural order.

func encodeKey(v Value) string {
	switch v := v.(type) {
	case int64: // flipping the sign bit puts negatives first
		return string(binary.BigEndian.AppendUint64(nil, uint64(v)^1<<63))
	default: // terminated, so no string's key is a prefix of another's
		return strings.ReplaceAll(v.(string), "\x00", "\x00\xff") + "\x00\x01"
	}
}

// after returns the first string greater than every one starting with prefix,
// which must hold a byte other than 0xff.
func after(prefix string) string {
	// By byte: strings.TrimRight would read the cutset as UTF-8, and drop any
	// byte that is not valid text.
	end := []byte(prefix)
	for end[len(end)-1] == 0xff {
		end = end[:len(end)-1]
	}
	end[len(end)-1]++
	return string(end)
}

type table struct {
	Name    string
	Columns []column
	Primary string
	Indexes []string
}

func (t *table) position(name string) int {
	return slices.IndexFunc(t.Columns, func(c column) bool { return c.Name == name })
}

func (t *table) check(name string, v Value) error {
	i := t.position(name)
	if i < 0 {
		return fmt.Errorf("table %s has no column %q", t.Name, name)
	}
	if _, text := v.(string); text != t.Columns[i].Text {
		return fmt.Errorf("column %s: wrong type for %v", name, v)
	}
	return nil
}

func (t *table) rowPrefix() string                { return "r/" + t.Name + "/" }
func (t *table) indexPrefix(column string) string { return "i/" + t.Name + "/" + column + "/" }

func encode(value any) []byte {
	var buffer bytes.Buffer
	if err := gob.NewEncoder(&buffer).Encode(value); err != nil {
		panic(err) // only our own types are encoded
	}
	return buffer.Bytes()
}

func decode(data []byte, into any) error { return gob.NewDecoder(bytes.NewReader(data)).Decode(into) }

func init() {
	gob.Register(int64(0))
	gob.Register("")
}

type row []Value

// Result is what a statement produced.
type Result struct {
	Columns  []string  `json:"columns,omitempty"`
	Rows     [][]Value `json:"rows,omitempty"`
	Affected int       `json:"affected"`
	Plan     []string  `json:"plan,omitempty"` // how rows were found
}

// Store is a transaction's view of an ordered key space. The SQL layer needs
// nothing else, so it runs on one node's Txn or across a cluster.
type Store interface {
	Get(key string) ([]byte, error) // nil if there is no value
	Scan(from, to string) ([]bptree.Pair, error)
	Set(key string, value []byte)
	Delete(key string)
	// Watch makes the commit fail if key has changed since the transaction
	// began, even without serializable isolation.
	Watch(key string)
	// Serialize does the same for everything read from now on.
	Serialize()
}

type executor struct{ Store }

// Exec runs one statement inside the transaction. After an error the
// transaction may hold part of the statement's writes, so roll it back.
func (t *Txn) Exec(sql string) (Result, error) { return Execute(t, sql) }

// Execute runs one statement against a store.
func Execute(store Store, sql string) (Result, error) {
	t := executor{store}
	s, err := parse(sql)
	if err != nil {
		return Result{}, err
	}
	if s.explain && s.kind != "select" {
		return Result{}, fmt.Errorf("EXPLAIN works on SELECT only")
	}
	switch s.kind {
	case "create":
		return Result{}, t.create(s)
	case "index":
		return Result{}, t.createIndex(s)
	}
	tbl, err := t.table(s.table)
	if err != nil {
		return Result{}, err
	}
	switch s.kind {
	case "insert":
		return t.insert(tbl, s)
	case "select":
		return t.selectRows(tbl, s)
	default:
		return t.change(tbl, s)
	}
}

func (t executor) table(name string) (*table, error) {
	// A transaction that wrote under an old definition must not commit, even
	// without serializable isolation: its writes could miss a new index.
	t.Watch("c/" + name)
	data, err := t.Get("c/" + name)
	if err != nil {
		return nil, err
	}
	if data == nil {
		return nil, fmt.Errorf("no table %q", name)
	}
	tbl := &table{}
	return tbl, decode(data, tbl)
}

func (t executor) create(s statement) error {
	if data, err := t.Get("c/" + s.table); err != nil || data != nil {
		return cmp.Or(err, fmt.Errorf("table %q already exists", s.table))
	}
	if s.primary == "" {
		return fmt.Errorf("a PRIMARY KEY is required")
	}
	seen := map[string]bool{}
	for _, c := range s.columns {
		if seen[c.Name] || strings.Contains(c.Name, ".") {
			return fmt.Errorf("bad or repeated column %q", c.Name)
		}
		seen[c.Name] = true
	}
	if strings.Contains(s.table, ".") {
		return fmt.Errorf("bad table name %q", s.table)
	}
	t.Set("c/"+s.table, encode(table{Name: s.table, Columns: s.columns, Primary: s.primary}))
	return nil
}

func (t executor) createIndex(s statement) error {
	// Nor may an index commit if rows changed while it was being built.
	t.Serialize()
	tbl, err := t.table(s.table)
	if err != nil {
		return err
	}
	at := tbl.position(s.index)
	if at < 0 || s.index == tbl.Primary || slices.Contains(tbl.Indexes, s.index) {
		return fmt.Errorf("cannot index column %q", s.index)
	}
	pairs, err := t.Scan(tbl.rowPrefix(), after(tbl.rowPrefix()))
	if err != nil {
		return err
	}
	for _, p := range pairs {
		var r row
		if err := decode(p.Value, &r); err != nil {
			return err
		}
		t.addIndex(tbl, s.index, r)
	}
	tbl.Indexes = append(tbl.Indexes, s.index)
	// Writers watch the definition, so this makes those still open conflict.
	t.Set("c/"+tbl.Name, encode(tbl))
	return nil
}

func (t executor) indexKey(tbl *table, column string, r row) string {
	return tbl.indexPrefix(column) + encodeKey(r[tbl.position(column)]) + encodeKey(r[tbl.position(tbl.Primary)])
}

func (t executor) addIndex(tbl *table, column string, r row) {
	t.Set(t.indexKey(tbl, column, r), []byte(encodeKey(r[tbl.position(tbl.Primary)])))
}

func (t executor) insert(tbl *table, s statement) (Result, error) {
	if len(s.values) != len(tbl.Columns) {
		return Result{}, fmt.Errorf("table %s has %d columns", tbl.Name, len(tbl.Columns))
	}
	for i, v := range s.values {
		if err := tbl.check(tbl.Columns[i].Name, v); err != nil {
			return Result{}, err
		}
	}
	r := row(s.values)
	key := tbl.rowPrefix() + encodeKey(r[tbl.position(tbl.Primary)])
	if old, err := t.Get(key); err != nil || old != nil {
		return Result{}, cmp.Or(err, fmt.Errorf("duplicate primary key %v", r[tbl.position(tbl.Primary)]))
	}
	t.Set(key, encode(r))
	for _, column := range tbl.Indexes {
		t.addIndex(tbl, column, r)
	}
	return Result{Affected: 1}, nil
}

// bounds narrows a key range under prefix using the conditions on column.
func bounds(prefix, column string, where []condition) (from, to string, used bool) {
	from, to = prefix, after(prefix)
	for _, c := range where {
		if c.column != column {
			continue
		}
		key := prefix + encodeKey(c.value)
		switch c.op {
		case "=":
			from, to = max(from, key), min(to, after(key))
		case ">=":
			from = max(from, key)
		case ">":
			from = max(from, after(key))
		case "<":
			to = min(to, key)
		case "<=":
			to = min(to, after(key))
		}
		used = true
	}
	return from, max(from, to), used
}

// find returns the rows matching every condition. It prefers the primary key,
// then an index, and otherwise reads the whole table.
func (t executor) find(tbl *table, where []condition) (rows []row, plan string, err error) {
	for _, c := range where {
		if err := tbl.check(c.column, c.value); err != nil {
			return nil, "", err
		}
	}
	var pairs []bptree.Pair
	if from, to, ok := bounds(tbl.rowPrefix(), tbl.Primary, where); ok {
		plan = "primary key range on " + tbl.Name
		if slices.ContainsFunc(where, func(c condition) bool { return c.column == tbl.Primary && c.op == "=" }) {
			plan = "primary key lookup on " + tbl.Name
		}
		pairs, err = t.Scan(from, to)
	} else {
		for _, column := range tbl.Indexes {
			from, to, ok := bounds(tbl.indexPrefix(column), column, where)
			if !ok {
				continue
			}
			plan = "index " + column + " on " + tbl.Name
			entries, err := t.Scan(from, to)
			if err != nil {
				return nil, "", err
			}
			for _, e := range entries {
				key := tbl.rowPrefix() + string(e.Value)
				data, err := t.Get(key)
				if err != nil {
					return nil, "", err
				}
				if data != nil {
					pairs = append(pairs, bptree.Pair{Key: key, Value: data})
				}
			}
			break
		}
		if plan == "" {
			plan = "full scan of " + tbl.Name
			pairs, err = t.Scan(tbl.rowPrefix(), after(tbl.rowPrefix()))
		}
	}
	if err != nil {
		return nil, "", err
	}
	for _, p := range pairs {
		var r row
		if err := decode(p.Value, &r); err != nil {
			return nil, "", err
		}
		if matches(tbl, r, where) {
			rows = append(rows, r)
		}
	}
	return rows, plan, nil
}

func compare(a, b Value) int {
	if x, ok := a.(int64); ok {
		return cmp.Compare(x, b.(int64))
	}
	return strings.Compare(a.(string), b.(string))
}

func matches(tbl *table, r row, where []condition) bool {
	for _, c := range where {
		order := compare(r[tbl.position(c.column)], c.value)
		ok := map[string]bool{"=": order == 0, "<": order < 0, ">": order > 0, "<=": order <= 0, ">=": order >= 0}[c.op]
		if !ok {
			return false
		}
	}
	return true
}

// resolve finds which of the tables a possibly qualified column belongs to.
func resolve(tables []*table, name string) (int, string, error) {
	qualifier, column, qualified := strings.Cut(name, ".")
	if !qualified {
		column = name
	}
	found := -1
	for i, t := range tables {
		if (!qualified || t.Name == qualifier) && t.position(column) >= 0 {
			if found >= 0 {
				return 0, "", fmt.Errorf("column %q is ambiguous", name)
			}
			found = i
		}
	}
	if found < 0 {
		return 0, "", fmt.Errorf("unknown column %q", name)
	}
	return found, column, nil
}

func (t executor) selectRows(first *table, s statement) (Result, error) {
	tables := []*table{first}
	if s.join != "" {
		second, err := t.table(s.join)
		if err != nil {
			return Result{}, err
		}
		if second.Name == first.Name {
			return Result{}, fmt.Errorf("joining a table with itself is not supported")
		}
		tables = append(tables, second)
	}
	// Push each condition down to the table it names.
	where := make([][]condition, len(tables))
	for _, c := range s.where {
		i, column, err := resolve(tables, c.column)
		if err != nil {
			return Result{}, err
		}
		where[i] = append(where[i], condition{column, c.op, c.value})
	}

	var result Result
	var joined [][]row // one row per table
	outer, plan, err := t.find(first, where[0])
	if err != nil {
		return result, err
	}
	result.Plan = []string{plan}
	if s.join == "" {
		for _, r := range outer {
			joined = append(joined, []row{r})
		}
	} else {
		a, aColumn, errA := resolve(tables, s.on[0])
		b, bColumn, errB := resolve(tables, s.on[1])
		if err := cmp.Or(errA, errB); err != nil {
			return result, err
		}
		if a == b {
			return result, fmt.Errorf("ON must compare the two tables")
		}
		if a == 1 {
			aColumn, bColumn = bColumn, aColumn
		}
		second := tables[1]
		if second.Columns[second.position(bColumn)].Text != first.Columns[first.position(aColumn)].Text {
			return result, fmt.Errorf("ON compares different types")
		}
		inner := "" // nested loop: each outer row looks up its partners
		for _, r := range outer {
			lookup := condition{bColumn, "=", r[first.position(aColumn)]}
			partners, plan, err := t.find(second, append([]condition{lookup}, where[1]...))
			if err != nil {
				return result, err
			}
			inner = plan
			for _, p := range partners {
				joined = append(joined, []row{r, p})
			}
		}
		if inner != "" {
			result.Plan = append(result.Plan, "nested loop with "+inner)
		}
	}

	if s.orderBy != "" {
		i, column, err := resolve(tables, s.orderBy)
		if err != nil {
			return result, err
		}
		at := tables[i].position(column)
		slices.SortStableFunc(joined, func(a, b []row) int {
			if s.desc {
				a, b = b, a
			}
			return compare(a[i][at], b[i][at])
		})
		result.Plan = append(result.Plan, "sort by "+s.orderBy)
	}

	type source struct{ table, column int }
	var sources []source
	if s.count {
		result.Columns = []string{"count"}
		result.Rows = [][]Value{{int64(len(joined))}}
		if s.limit == 0 {
			result.Rows = nil
		}
		return t.explained(s, result), nil
	}
	if s.fields == nil {
		for i, tbl := range tables {
			for j, c := range tbl.Columns {
				sources, result.Columns = append(sources, source{i, j}), append(result.Columns, c.Name)
			}
		}
	}
	for _, field := range s.fields {
		i, column, err := resolve(tables, field)
		if err != nil {
			return result, err
		}
		sources, result.Columns = append(sources, source{i, tables[i].position(column)}), append(result.Columns, field)
	}
	if s.limit >= 0 && s.limit < len(joined) {
		joined = joined[:s.limit]
	}
	for _, rows := range joined {
		var out []Value
		for _, src := range sources {
			out = append(out, rows[src.table][src.column])
		}
		result.Rows = append(result.Rows, out)
	}
	return t.explained(s, result), nil
}

// explained replaces the rows with the plan for EXPLAIN.
func (t executor) explained(s statement, r Result) Result {
	if !s.explain {
		return r
	}
	out := Result{Columns: []string{"plan"}, Plan: r.Plan}
	for _, step := range r.Plan {
		out.Rows = append(out.Rows, []Value{step})
	}
	return out
}

// change runs UPDATE and DELETE.
func (t executor) change(tbl *table, s statement) (Result, error) {
	for name, v := range s.set {
		if err := tbl.check(name, v); err != nil {
			return Result{}, err
		}
		if name == tbl.Primary {
			return Result{}, fmt.Errorf("the primary key cannot be updated")
		}
	}
	rows, plan, err := t.find(tbl, s.where)
	if err != nil {
		return Result{}, err
	}
	for _, r := range rows {
		key := tbl.rowPrefix() + encodeKey(r[tbl.position(tbl.Primary)])
		for _, column := range tbl.Indexes {
			t.Delete(t.indexKey(tbl, column, r))
		}
		if s.kind == "delete" {
			t.Delete(key)
			continue
		}
		for name, v := range s.set {
			r[tbl.position(name)] = v
		}
		t.Set(key, encode(r))
		for _, column := range tbl.Indexes {
			t.addIndex(tbl, column, r)
		}
	}
	return Result{Affected: len(rows), Plan: []string{plan}}, nil
}
