package infer

import (
	"fmt"
	"strings"
)

// Type is a type: a variable not yet known, or a constructor with its
// arguments.
type Type struct {
	// A variable has no name. Once it is found to be another type, link says
	// which.
	name  string // int, bool, list, pair or func
	args  []*Type
	link  *Type
	level int // of a variable: how many lets were open when it was made
}

var (
	intType  = &Type{name: "int"}
	boolType = &Type{name: "bool"}
)

func list(of *Type) *Type        { return &Type{name: "list", args: []*Type{of}} }
func pair(a, b *Type) *Type      { return &Type{name: "pair", args: []*Type{a, b}} }
func arrow(from, to *Type) *Type { return &Type{name: "func", args: []*Type{from, to}} }

// generic is the level of a variable that stands for any type: each use of the
// name gets its own copy.
const generic = 1 << 30

// ANCHOR: unify

// find follows a variable to what it has been found to be.
func find(t *Type) *Type {
	for t.link != nil {
		if t.link.link != nil {
			t.link = t.link.link
		}
		t = t.link
	}
	return t
}

// unify makes two types the same by giving variables values, and reports
// whether it could. It changes as little as it has to, which is why the types
// found are the most general.
func unify(a, b *Type, done map[[2]*Type]bool) error {
	a, b = find(a), find(b)
	switch {
	case a == b || done[[2]*Type{a, b}]:
		return nil
	case a.name == "":
		if err := adjust(b, a, a.level, map[*Type]bool{}); err != nil {
			return err
		}
		a.link = b
		return nil
	case b.name == "":
		return unify(b, a, done)
	case a.name != b.name:
		return fmt.Errorf("%s is not %s", describe(a), describe(b))
	}
	// Remember the pair: types share their parts, and comparing them as trees
	// could take time exponential in the size of the program.
	done[[2]*Type{a, b}] = true
	for i := range a.args {
		if err := unify(a.args[i], b.args[i], done); err != nil {
			return err
		}
	}
	return nil
}

// adjust prepares t to be the value of variable v. It fails if v is inside t,
// which would make an infinite type. Variables in t that are newer than v now
// live as long as v does.
func adjust(t, v *Type, level int, seen map[*Type]bool) error {
	t = find(t)
	if t == v {
		return fmt.Errorf("a type would contain itself")
	}
	if seen[t] {
		return nil
	}
	seen[t] = true
	if t.name == "" {
		t.level = min(t.level, level)
	}
	for _, a := range t.args {
		if err := adjust(a, v, level, seen); err != nil {
			return err
		}
	}
	return nil
}

// ANCHOR_END: unify

// ANCHOR: generalize

// generalize marks as generic the variables of t made inside the let that has
// just closed. Those from further out are still tied to the surroundings, and
// stay as they are.
func generalize(t *Type, level int, seen map[*Type]bool) {
	t = find(t)
	if seen[t] {
		return
	}
	seen[t] = true
	if t.name == "" && t.level > level {
		t.level = generic
	}
	for _, a := range t.args {
		generalize(a, level, seen)
	}
}

// instantiate copies a type, with new variables in place of the generic ones.
func instantiate(t *Type, level int, copies map[*Type]*Type) *Type {
	t = find(t)
	if c, ok := copies[t]; ok {
		return c
	}
	c := t
	switch {
	case t.name == "":
		if t.level == generic {
			c = &Type{level: level}
		}
	case len(t.args) > 0:
		args, changed := make([]*Type, len(t.args)), false
		for i, a := range t.args {
			args[i] = instantiate(a, level, copies)
			changed = changed || args[i] != find(a)
		}
		if changed {
			c = &Type{name: t.name, args: args}
		}
	}
	copies[t] = c
	return c
}

// ANCHOR_END: generalize

// maxPrint bounds the text of a type, which can be exponentially longer than
// the program.
const maxPrint = 400

type printer struct {
	strings.Builder
	names map[*Type]string
}

func (p *printer) write(t *Type, level int) {
	if p.Len() > maxPrint {
		return
	}
	t = find(t)
	switch t.name {
	case "":
		name, ok := p.names[t]
		if !ok {
			n := len(p.names)
			name = "'" + string(rune('a'+n%26))
			if n >= 26 {
				name += fmt.Sprint(n / 26)
			}
			p.names[t] = name
		}
		p.WriteString(name)
	case "func", "pair":
		// -> binds loosest and to the right; * binds tighter.
		op, own := " -> ", 0
		if t.name == "pair" {
			op, own = " * ", 1
		}
		if level > own {
			p.WriteByte('(')
		}
		p.write(t.args[0], own+1)
		p.WriteString(op)
		right := own
		if t.name == "pair" {
			right = 2
		}
		p.write(t.args[1], right)
		if level > own {
			p.WriteByte(')')
		}
	case "list":
		p.write(t.args[0], 2)
		p.WriteString(" list")
	default:
		p.WriteString(t.name)
	}
}

// String writes a type as in ML: 'a -> 'a list.
func (t *Type) String() string {
	p := &printer{names: map[*Type]string{}}
	p.write(t, 0)
	if p.Len() > maxPrint {
		return p.String()[:maxPrint] + "..."
	}
	return p.String()
}

func describe(t *Type) string {
	switch find(t).name {
	case "func":
		return "a function"
	case "list":
		return "a list"
	case "pair":
		return "a pair"
	case "int":
		return "an int"
	}
	return "a bool"
}
