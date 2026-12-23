package sqldb

import (
	"cmp"
	"encoding/binary"
	"encoding/gob"
	"fmt"
	"slices"
	"strings"

	"github.com/muratcanozdemir/data_structures/capstone/bptree"
	"github.com/muratcanozdemir/data_structures/capstone/gobs"
)

// Keys in the store:
//
//	c/<table>                        table definition
//	r/<table>/<primary key>          row
//	i/<table>/<column>/<value><pk>   index entry, holding the primary key
//	s/<table>                        statistics, from the last ANALYZE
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
	data, err := gobs.Encode(value)
	if err != nil {
		panic(err) // only our own types are encoded
	}
	return data
}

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
func Execute(store Store, sql string) (_ Result, err error) {
	defer statements.Time()(&err)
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
	case "analyze":
		return t.analyze(tbl)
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
	return tbl, gobs.Decode(data, tbl)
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
		if err := gobs.Decode(p.Value, &r); err != nil {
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

// find returns the rows matching every condition, read the given way.
func (t executor) find(tbl *table, where []condition, way access) (rows []row, err error) {
	var pairs []bptree.Pair
	switch way.how {
	case 'p':
		from, to, _ := bounds(tbl.rowPrefix(), tbl.Primary, where)
		pairs, err = t.Scan(from, to)
	case 'i':
		column := tbl.Columns[way.column].Name
		from, to, _ := bounds(tbl.indexPrefix(column), column, where)
		entries, err := t.Scan(from, to)
		if err != nil {
			return nil, err
		}
		for _, e := range entries {
			key := tbl.rowPrefix() + string(e.Value)
			data, err := t.Get(key)
			if err != nil {
				return nil, err
			}
			if data != nil {
				pairs = append(pairs, bptree.Pair{Key: key, Value: data})
			}
		}
	default:
		pairs, err = t.Scan(tbl.rowPrefix(), after(tbl.rowPrefix()))
	}
	if err != nil {
		return nil, err
	}
	for _, p := range pairs {
		var r row
		if err := gobs.Decode(p.Value, &r); err != nil {
			return nil, err
		}
		if matches(tbl, r, where) {
			rows = append(rows, r)
		}
	}
	return rows, nil
}

// Compare orders two values of the same kind: numbers by size, text by bytes.
// Mixed kinds panic; the planner has already checked the types.
func Compare(a, b Value) int {
	if x, ok := a.(int64); ok {
		return cmp.Compare(x, b.(int64))
	}
	return strings.Compare(a.(string), b.(string))
}

func matches(tbl *table, r row, where []condition) bool {
	for _, c := range where {
		order := Compare(r[tbl.position(c.column)], c.value)
		ok := map[string]bool{"=": order == 0, "<": order < 0, ">": order > 0, "<=": order <= 0, ">=": order >= 0}[c.op]
		if !ok {
			return false
		}
	}
	return true
}

// resolve finds which of the tables a possibly qualified column belongs to.
func resolve(tables []*table, name string) (ref, error) {
	qualifier, column, qualified := strings.Cut(name, ".")
	if !qualified {
		column = name
	}
	found := ref{-1, 0}
	for i, t := range tables {
		if at := t.position(column); (!qualified || t.Name == qualifier) && at >= 0 {
			if found.table >= 0 {
				return ref{}, fmt.Errorf("column %q is ambiguous", name)
			}
			found = ref{i, at}
		}
	}
	if found.table < 0 {
		return ref{}, fmt.Errorf("unknown column %q", name)
	}
	return found, nil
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
	for i, c := range s.where {
		at, err := resolve([]*table{tbl}, c.column) // which may name the table too
		if err != nil {
			return Result{}, err
		}
		s.where[i].column = tbl.Columns[at.column].Name
		if err := tbl.check(s.where[i].column, c.value); err != nil {
			return Result{}, err
		}
	}
	stats, err := t.stats(tbl)
	if err != nil {
		return Result{}, err
	}
	way, _ := cheapest(tbl, stats, s.where, -1)
	plan := describeAccess(tbl, way, s.where, -1)
	rows, err := t.find(tbl, s.where, way)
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
