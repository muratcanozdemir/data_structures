package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestCommand(t *testing.T) {
	var out bytes.Buffer
	if err := command(4, 3, &out); err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(out.String(), `got "the contents of record 3"`); got != 2 {
		t.Errorf("%d records fetched:\n%s", got, out.String())
	}
	for _, bad := range [][2]int{{0, 0}, {5000, 0}, {4, 4}} {
		if command(bad[0], bad[1], &out) == nil {
			t.Error(bad, "was accepted")
		}
	}
}
