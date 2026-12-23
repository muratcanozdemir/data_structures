package ledger

import (
	"os"
	"path/filepath"
	"testing"
)

// A prover clears away the proof it was writing when it stopped.
func TestHalfWrittenProofIsRemoved(t *testing.T) {
	dir := t.TempDir()
	left := filepath.Join(dir, "3.proof.tmp-1")
	if err := os.WriteFile(left, []byte("half"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := NewProver(dir, Config{}, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(left); err == nil {
		t.Error("a half written proof was left")
	}
}
