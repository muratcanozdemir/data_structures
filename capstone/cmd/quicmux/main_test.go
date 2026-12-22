package main

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

func TestCommand(t *testing.T) {
	var out bytes.Buffer
	if err := command(50, 10*time.Millisecond, &out); err != nil {
		t.Fatal(err)
	}
	if strings.Count(out.String(), "one stream") != 4 {
		t.Error(out.String())
	}
	if command(0, time.Millisecond, &out) == nil || command(1, -1, &out) == nil {
		t.Error("a bad argument was accepted")
	}
}
