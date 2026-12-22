package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestCommand(t *testing.T) {
	var out bytes.Buffer
	if err := command(1024, &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"3 3 3 3 3 3 3 3", "1024 positions: 1 tree(s)", "64 positions: 2 tree(s)"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q in:\n%s", want, out.String())
		}
	}
	if command(0, &out) == nil {
		t.Error("no blocks were accepted")
	}
}
