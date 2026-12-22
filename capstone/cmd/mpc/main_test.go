package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestCommand(t *testing.T) {
	var out bytes.Buffer
	if err := command("", 1, &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"total 435000, average 87000", "total 600000", "the first has more: true", "  false\n"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q in:\n%s", want, out.String())
		}
	}
	out.Reset()
	if err := command("1, 2, 3", 1, &out); err != nil || !strings.Contains(out.String(), "total 6") {
		t.Fatal(err, out.String())
	}
	for _, bad := range []string{"x", "1,2"} {
		if command(bad, 1, &out) == nil {
			t.Error(bad, "was accepted")
		}
	}
}
