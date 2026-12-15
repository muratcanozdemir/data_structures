package sqldb

import "fmt"

// A Select is a parsed single-table SELECT, for engines that store rows their
// own way (see package columnar) but speak this dialect.
type Select struct {
	Table   string
	Fields  []Field // empty means *
	Where   []Cond  // joined by AND
	GroupBy []string
	OrderBy *Field
	Desc    bool
	Limit   int // -1 means none
}

// A Field is a column, or an aggregate of one.
type Field struct {
	Function string // "", "count", "sum", "min" or "max"
	Column   string // empty for COUNT(*)
}

func (f Field) String() string { return field{f.Function, f.Column}.String() }

// A Cond compares a column with a constant. Op is one of = < > <= >=.
type Cond struct {
	Column, Op string
	Value      Value // an int64 or a string
}

// ParseSelect parses one SELECT without joins.
func ParseSelect(sql string) (Select, error) {
	s, err := parse(sql)
	switch {
	case err != nil:
		return Select{}, err
	case s.kind != "select" || s.explain:
		return Select{}, fmt.Errorf("expected a plain SELECT")
	case len(s.joins) > 0:
		return Select{}, fmt.Errorf("joins are not supported here")
	}
	out := Select{Table: s.table, GroupBy: s.groupBy, Desc: s.desc, Limit: s.limit}
	for _, f := range s.fields {
		out.Fields = append(out.Fields, Field{f.function, f.column})
	}
	for _, c := range s.where {
		out.Where = append(out.Where, Cond{c.column, c.op, c.value})
	}
	if s.orderBy != nil {
		by := Field{s.orderBy.function, s.orderBy.column}
		out.OrderBy = &by
	}
	return out, nil
}
