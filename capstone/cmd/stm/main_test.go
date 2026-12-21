package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestRun(t *testing.T) {
	var out bytes.Buffer
	if err := run(5, 3, 200, 1, &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"bank: 5 accounts", "0 saw another total", "pipeline: 3 producers", "should be 179700"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q in:\n%s", want, out.String())
		}
	}
	if run(1, 3, 200, 1, &out) == nil || run(5, 0, 200, 1, &out) == nil || run(5, 3, 0, 1, &out) == nil {
		t.Fatal("a bad argument was accepted")
	}
}
