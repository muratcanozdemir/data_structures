package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestRun(t *testing.T) {
	var out bytes.Buffer
	if err := run(600, 8, 16, 20, &out); err != nil {
		t.Fatal(err)
	}
	if lines := strings.Split(strings.TrimSpace(out.String()), "\n"); len(lines) != 8 {
		t.Fatalf("%d lines:\n%s", len(lines), out.String())
	}
	if err := run(5, 8, 16, 20, &out); err == nil {
		t.Fatal("a handful of keys was accepted")
	}
}
