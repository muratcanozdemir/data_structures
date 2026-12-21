package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestRun(t *testing.T) {
	var out bytes.Buffer
	if err := run(1000, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "nodes made by Set") {
		t.Fatalf("output:\n%s", out.String())
	}
	if err := run(3, &out); err == nil {
		t.Fatal("a handful of entries was accepted")
	}
}
