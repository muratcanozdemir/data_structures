package zkc

import (
	"os"
	"path/filepath"
	"testing"
)

// Whatever the source, the compiler returns a program or an error. It does
// not panic or loop.
func FuzzCompile(f *testing.F) {
	files, _ := filepath.Glob("programs/*")
	for _, name := range files {
		if source, err := os.ReadFile(name); err == nil {
			f.Add(string(source))
		}
	}
	f.Add("")
	f.Add("fn main() {")
	f.Fuzz(func(t *testing.T, source string) {
		Compile(source)
		Build(source)
	})
}
