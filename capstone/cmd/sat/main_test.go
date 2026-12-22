package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestRun(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"p cnf 2 2\n1 2 0\n-1 0\n", "s SATISFIABLE\nv -1 2 0\n"},
		{"p cnf 1 2\n1 0\n-1 0\n", "s UNSATISFIABLE\n"},
	} {
		var out bytes.Buffer
		if err := run(nil, true, 0, strings.NewReader(tc.in), &out); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out.String(), tc.want) {
			t.Errorf("%q gave %q, want %q in it", tc.in, out.String(), tc.want)
		}
	}
	if run(nil, false, 0, strings.NewReader("junk"), &bytes.Buffer{}) == nil {
		t.Error("a file that is not DIMACS")
	}
	if run([]string{"a", "b"}, false, 0, nil, nil) == nil {
		t.Error("two files")
	}
	if run([]string{"/no/such/file"}, false, 0, nil, nil) == nil {
		t.Error("a missing file")
	}
}

func TestLongModelWraps(t *testing.T) {
	var in strings.Builder
	in.WriteString("p cnf 60 1\n")
	for range 60 {
		in.WriteString("1 ")
	}
	in.WriteString("0\n")
	var out bytes.Buffer
	if err := run(nil, true, 0, strings.NewReader(in.String()), &out); err != nil {
		t.Fatal(err)
	}
	for line := range strings.SplitSeq(out.String(), "\n") {
		if len(line) > 80 {
			t.Errorf("line of %d characters", len(line))
		}
	}
}
