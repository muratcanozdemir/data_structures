package transcript

import (
	"bytes"
	"testing"
)

func TestChallenges(t *testing.T) {
	say := func(parts ...string) []byte {
		tr := New("test")
		for _, p := range parts {
			tr.Append("m", []byte(p))
		}
		return tr.Challenge("c", 40)
	}
	if !bytes.Equal(say("ab", "c"), say("ab", "c")) {
		t.Fatal("the same messages give different challenges")
	}
	for _, other := range [][]byte{say("a", "bc"), say("abc"), say("c", "ab"), say("ab", "c", "")} {
		if bytes.Equal(say("ab", "c"), other) {
			t.Fatal("different messages give the same challenge")
		}
	}
	tr := New("test")
	if bytes.Equal(tr.Challenge("c", 32), tr.Challenge("c", 32)) {
		t.Fatal("a challenge repeats")
	}
}
