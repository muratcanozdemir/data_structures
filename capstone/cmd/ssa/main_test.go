package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCommand(t *testing.T) {
	var out bytes.Buffer
	if err := command(nil, &out); err != nil || !strings.Contains(out.String(), "ten variables") {
		t.Fatalf("%v\n%s", err, out.String())
	}
	path := filepath.Join(t.TempDir(), "p.zk")
	if err := os.WriteFile(path, []byte("input x\noutput x + 0"), 0o600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := command([]string{path}, &out); err != nil || !strings.Contains(out.String(), "after the passes") {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if command([]string{path, path}, &out) == nil || command([]string{path + "x"}, &out) == nil || show("let", &out) == nil {
		t.Error("a bad argument was accepted")
	}
}
