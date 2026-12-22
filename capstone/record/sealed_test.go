package record

import (
	"errors"
	"io/fs"
	"testing"

	"github.com/muratcanozdemir/data_structures/capstone/disk"
)

func TestSealedFile(t *testing.T) {
	d := disk.NewMem()
	if err := d.MkdirAll("/d"); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadSealedOn(d, "/d/f"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("a file that is not there:", err)
	}
	if err := WriteSealedOn(d, "/d/f", []byte("content")); err != nil {
		t.Fatal(err)
	}
	if got, err := ReadSealedOn(d, "/d/f"); err != nil || string(got) != "content" {
		t.Fatal(got, err)
	}
	damaged := Seal([]byte("content"))
	damaged[len(damaged)-1] ^= 1
	if err := WriteFileOn(d, "/d/f", damaged); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadSealedOn(d, "/d/f"); !errors.Is(err, ErrCorrupt) {
		t.Fatal("a damaged file:", err)
	}
}
