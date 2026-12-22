package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/muratcanozdemir/data_structures/capstone/symex"
)

func TestCommand(t *testing.T) {
	dir := t.TempDir()
	write := func(name, src string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	max, one := write("max.asm", larger), write("one.asm", "li r0, 1")
	bad := write("bad.asm", "nonsense")
	for _, c := range []struct {
		args       []string
		want, same string
		says       string
	}{
		{nil, "", "", "wrong somewhere"},
		{[]string{max, "?", "7"}, "", "", "2 paths"},
		{[]string{max, "?", "7"}, "9", "", "give [9]"},
		{[]string{max, "?", "7"}, "3", "", "no run gives 3"},
		{[]string{max, "?", "?"}, "", max, "no run tells them apart"},
		{[]string{max, "?", "?"}, "", one, "they differ"},
	} {
		var out bytes.Buffer
		if err := command(c.args, c.want, c.same, symex.Limits{}, &out); err != nil || !strings.Contains(out.String(), c.says) {
			t.Errorf("%v %q %q: %v\n%s", c.args, c.want, c.same, err, out.String())
		}
	}
	var out bytes.Buffer
	if err := command([]string{write("loop.asm", "l:\njz r0, l")}, "", "", symex.Limits{Steps: 5}, &out); err != nil || !strings.Contains(out.String(), "not every path") {
		t.Errorf("%v\n%s", err, out.String())
	}
	nine := append([]string{max}, strings.Fields("1 2 3 4 5 6 7 8 9")...)
	two := write("two.asm", "outputs 2")
	for _, c := range []struct {
		args       []string
		want, same string
	}{
		{[]string{dir + "/none"}, "", ""},
		{[]string{bad}, "", ""},
		{[]string{max, "x"}, "", ""},
		{[]string{max}, "x", ""},
		{[]string{max}, "", bad},
		{[]string{max}, "", two},
		{nine, "", ""},
		{nine, "1", ""},
	} {
		if command(c.args, c.want, c.same, symex.Limits{}, &out) == nil {
			t.Errorf("%v %q %q was accepted", c.args, c.want, c.same)
		}
	}
}
