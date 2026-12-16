package main

import (
	"strings"
	"testing"
)

const base = `pkg: x/p
BenchmarkA-8 100 100 ns/op 0 B/op
BenchmarkA-8 100 300 ns/op 0 B/op
BenchmarkA-8 100 110 ns/op 0 B/op
BenchmarkOnlyBase-8 1 5 ns/op
`

const head = `pkg: x/p
BenchmarkA-4 100 150 ns/op
BenchmarkA-4 100 160 ns/op
BenchmarkA-4 100 155 ns/op
BenchmarkNew-4 1 5 ns/op
`

func TestCompare(t *testing.T) {
	var out strings.Builder
	slower := compare(&out, read(strings.NewReader(base)), read(strings.NewReader(head)), 25)
	// The median ignores the one wild run: 110 to 155.
	if !strings.Contains(out.String(), "| x/p BenchmarkA | 110 | 155 | +40.9% |") {
		t.Fatal(out.String())
	}
	if strings.Contains(out.String(), "New") || strings.Contains(out.String(), "OnlyBase") {
		t.Fatal("a benchmark only one side has was compared:", out.String())
	}
	if len(slower) != 1 {
		t.Fatal(slower)
	}
	if slower = compare(&out, read(strings.NewReader(base)), read(strings.NewReader(head)), 0); slower != nil {
		t.Fatal("a limit of zero must never fail:", slower)
	}
}
