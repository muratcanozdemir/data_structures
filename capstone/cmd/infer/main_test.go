package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCommand(t *testing.T) {
	path := filepath.Join(t.TempDir(), "p.ml")
	if err := os.WriteFile(path, []byte("1 + 2"), 0o600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := command([]string{path}, 100, &out); err != nil || out.String() != "3 : int\n" {
		t.Errorf("%q, %v", out.String(), err)
	}
	if command([]string{path + ".missing"}, 100, &out) == nil || command([]string{path, path}, 100, &out) == nil {
		t.Error("bad arguments were accepted")
	}
}

func TestDemo(t *testing.T) {
	var out bytes.Buffer
	if err := command(nil, 100, &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"map : ('a -> 'b) -> 'a list -> 'b list", "sum : int list -> int",
		"(979, [true, true, false, false, false]) : int * bool list", "contain itself"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q in:\n%s", want, out.String())
		}
	}
}

func TestRun(t *testing.T) {
	var out bytes.Buffer
	if err := run("let x = 1", 100, &out); err != nil || out.String() != "x : int\n" {
		t.Errorf("%q, %v", out.String(), err)
	}
	if run("1 + true", 100, &out) == nil || run("1 / 0", 100, &out) == nil {
		t.Error("a bad program was accepted")
	}
}
