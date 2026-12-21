package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestRun(t *testing.T) {
	var out bytes.Buffer
	if err := run(6, 24, 3000, 1, &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"9 10  <- more memory, more faults", "policies: 3000 references over 24 pages, 6 frames", "hit", "6 copies, 30 frames"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q in:\n%s", want, out.String())
		}
	}
	if run(1, 24, 3000, 1, &out) == nil || run(6, 6, 3000, 1, &out) == nil || run(6, 24, 0, 1, &out) == nil {
		t.Fatal("a bad argument was accepted")
	}
}
