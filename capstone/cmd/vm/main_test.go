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
	if err := command(nil, &out); err != nil || !strings.Contains(out.String(), "gave up") {
		t.Fatalf("%v\n%s", err, out.String())
	}
	path := filepath.Join(t.TempDir(), "p.ml")
	if err := os.WriteFile(path, []byte("let f x = x + 1 ;; f 2"), 0o600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := command([]string{path}, &out); err != nil || !strings.Contains(out.String(), "3 : int") {
		t.Fatalf("%v\n%s", err, out.String())
	}
	for _, src := range []string{"1 + true", "1 / 0"} {
		if show(src, &out) == nil {
			t.Errorf("%s was accepted", src)
		}
	}
	if command([]string{path, path}, &out) == nil || command([]string{path + "x"}, &out) == nil {
		t.Error("a bad argument was accepted")
	}
}
