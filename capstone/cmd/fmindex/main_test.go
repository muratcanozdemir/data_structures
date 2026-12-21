package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRun(t *testing.T) {
	dir := t.TempDir()
	text := filepath.Join(dir, "t.txt")
	if err := os.WriteFile(text, []byte("the cat sat on the mat"), 0o644); err != nil {
		t.Fatal(err)
	}
	idx := filepath.Join(dir, "t.idx")
	var out bytes.Buffer
	if err := run([]string{text, "the", "dog"}, 4, 3, 1, idx, "", &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"indexed 22 bytes", `"the": 2`, `0: "the ca"`, `"dog": 0`} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("no %q in\n%s", want, out.String())
		}
	}
	// The saved index answers without the text.
	os.Remove(text)
	var again bytes.Buffer
	if err := run([]string{"at"}, 0, 2, 9, "", idx, &again); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(again.String(), `"at": 3`) || !strings.Contains(again.String(), `5: " cat s"`) {
		t.Errorf("loaded index said\n%s", again.String())
	}
	for name, args := range map[string][]string{"no file": nil, "missing file": {"/no/such/file"}} {
		if run(args, 4, 3, 1, "", "", &out) == nil {
			t.Error(name)
		}
	}
	if run(nil, 0, 0, 0, "", "/no/such/index", &out) == nil {
		t.Error("missing index")
	}
	os.WriteFile(idx, []byte("junk"), 0o644)
	if run(nil, 0, 0, 0, "", idx, &out) == nil {
		t.Error("damaged index")
	}
}
