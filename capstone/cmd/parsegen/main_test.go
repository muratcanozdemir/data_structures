package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCommand(t *testing.T) {
	var out bytes.Buffer
	if err := command(nil, &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"settled by precedence", "shift/reduce", "14 parses", "by the table: (E"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q in:\n%s", want, out.String())
		}
	}
	path := filepath.Join(t.TempDir(), "g.y")
	src := "E -> E + E | E - E | E * E | E / E | E < E | E ^ E | num ;"
	if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{path}, {path, "num", "+"}} {
		out.Reset()
		if err := command(args, &out); err != nil || !strings.Contains(out.String(), "...") {
			t.Errorf("%v: %v\n%s", args, err, out.String())
		}
	}
	if command([]string{path + "x"}, &out) == nil || report("S", nil, &out) == nil {
		t.Error("a bad argument was accepted")
	}
}
