package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestCommand(t *testing.T) {
	var out bytes.Buffer
	if err := command(1, 3, &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"the deals of [2]", "holders [2 3]: a signature that verifies", "1 good parts", "one changed it is refused"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q in:\n%s", want, out.String())
		}
	}
	for _, bad := range [][2]int{{3, 3}, {1, 2}} {
		if command(bad[0], bad[1], &out) == nil {
			t.Error(bad, "was accepted")
		}
	}
}
