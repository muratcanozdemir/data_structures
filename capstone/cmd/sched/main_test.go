package main

import (
	"bytes"
	"math/rand/v2"
	"strings"
	"testing"
)

func TestRun(t *testing.T) {
	var out bytes.Buffer
	if err := run(1000, 4, 1, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "work stealing") || !strings.Contains(out.String(), "1000 nodes") {
		t.Fatalf("output:\n%s", out.String())
	}
	if run(3, 4, 1, &out) == nil || run(1000, 0, 1, &out) == nil {
		t.Fatal("a bad argument was accepted")
	}
}

func TestTreeIsUneven(t *testing.T) {
	var sizes []int
	tree := grow(rand.New(rand.NewPCG(5, 99)), 500)
	if tree.size() != 500 {
		t.Fatalf("%d nodes", tree.size())
	}
	for _, k := range tree.kids {
		sizes = append(sizes, k.size())
	}
	if len(sizes) > 1 && sizes[0] == sizes[len(sizes)-1] {
		t.Errorf("the root's subtrees are all of one size: %v", sizes)
	}
}
