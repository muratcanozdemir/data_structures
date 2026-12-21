package disk

import (
	"errors"
	"io/fs"
	"testing"
)

func TestMemRefusesRelativeDirectories(t *testing.T) {
	for _, path := range []string{"a", "a/b", "."} {
		if err := NewMem().MkdirAll(path); !errors.Is(err, fs.ErrInvalid) {
			t.Errorf("%q: %v", path, err)
		}
	}
}
