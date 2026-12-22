package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestCommand(t *testing.T) {
	var out bytes.Buffer
	if err := command("12, 7", "5, 6", &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"[17 13]", "[60 42]", "lost in the noise"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q in:\n%s", want, out.String())
		}
	}
	long := strings.Repeat("1,", 2048) + "1"
	for _, bad := range [][2]string{{"x", "1"}, {"1", "x"}, {"1,2", "1"}, {long, long}} {
		if command(bad[0], bad[1], &out) == nil {
			t.Error(bad[0][:1], "was accepted")
		}
	}
}
