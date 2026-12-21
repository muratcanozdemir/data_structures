package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestRun(t *testing.T) {
	var out bytes.Buffer
	if err := run(4096, &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"search:", "transpose:", "packed-memory array:", "veb", "ascending", "random"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("no %q in\n%s", want, out.String())
		}
	}
	if err := run(3, &out); err == nil {
		t.Fatal("a handful of keys was accepted")
	}
}
