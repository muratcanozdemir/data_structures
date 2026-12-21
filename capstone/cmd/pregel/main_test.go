package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestRun(t *testing.T) {
	var out bytes.Buffer
	if err := run(200, 6, 1, &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"algorithms:", "workers:", "loss:", "checkpoints written"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q in:\n%s", want, out.String())
		}
	}
	if run(5, 6, 1, &out) == nil || run(200, 0, 1, &out) == nil {
		t.Fatal("a bad argument was accepted")
	}
}
