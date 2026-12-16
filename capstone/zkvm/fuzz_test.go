package zkvm

import "testing"

// A program is source text from a stranger: it parses or is refused, and what
// parses stays within the size the trace has columns for.
func FuzzParse(f *testing.F) {
	for _, seed := range []string{
		"li r0, 5\nhalt",
		"loop: add r1, r1, r0 ; sum\njnz r0, loop\nhalt",
		"secret r2\nstore r1, r2\nload r3, r1\nhalt",
		"jmp nowhere", "li r9, 1", "li r0, 99999999999", ":", "", "halt\n" + "halt\n",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, source string) {
		p, err := Parse(source)
		if err == nil && len(p.code) > maxProgram {
			t.Fatalf("a program of %d instructions", len(p.code))
		}
	})
}
