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
	if err := command("", 4, &out); err != nil || strings.Count(out.String(), "new strings reversed") != 2 {
		t.Fatal(err, out.String())
	}
	dir := t.TempDir()
	write := func(name, text string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	out.Reset()
	if err := command(write("a", strings.Repeat("to be or not to be ", 4)), 2, &out); err != nil || !strings.Contains(out.String(), "it writes:") {
		t.Fatal(err, out.String())
	}
	for _, bad := range []struct {
		file  string
		steps int
	}{{"", 0}, {dir + "/none", 1}, {write("short", "hi"), 1}, {write("dull", strings.Repeat("a", 40)), 1}} {
		if command(bad.file, bad.steps, &out) == nil {
			t.Error(bad, "was accepted")
		}
	}
}
