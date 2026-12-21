package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestDemo(t *testing.T) {
	var out bytes.Buffer
	demo(&out)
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
