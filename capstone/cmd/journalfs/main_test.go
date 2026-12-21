package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestRun(t *testing.T) {
	var out bytes.Buffer
	if err := run(60, 2, 1, &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"cuts: 60 operations", "writeback", "data, async", "recovery:", "  400 "} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q in:\n%s", want, out.String())
		}
	}
	if run(5, 2, 1, &out) == nil || run(60, 0, 1, &out) == nil {
		t.Fatal("a bad argument was accepted")
	}
}
