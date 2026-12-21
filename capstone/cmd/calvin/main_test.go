package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestRun(t *testing.T) {
	var out bytes.Buffer
	if err := run(120, 3, 3, 2, 1, &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"epoch:", "cross:", "hot:", "same data as the others"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q in:\n%s", want, out.String())
		}
	}
	if run(5, 3, 3, 2, 1, &out) == nil || run(120, 0, 3, 2, 1, &out) == nil {
		t.Fatal("a bad argument was accepted")
	}
	out.Reset()
	if err := run(30, 2, 1, 1, 1, &out); err != nil || !strings.Contains(out.String(), "skipped") {
		t.Fatalf("one replica: %v\n%s", err, out.String())
	}
}
