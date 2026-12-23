package hotstuff

import "testing"

func TestFirstBlocksIsBoundedBySize(t *testing.T) {
	block := func(size int) Block { return Block{Commands: [][]byte{make([]byte, size)}} }
	chain := []Block{block(maxBytes / 2), block(maxBytes / 2), block(1)}
	if got := len(firstBlocks(chain)); got != 2 {
		t.Errorf("%d blocks, want 2", got)
	}
	if got := len(firstBlocks([]Block{block(maxBytes + 1), block(1)})); got != 1 {
		t.Errorf("%d blocks, want the large one alone", got)
	}
	if got := len(firstBlocks(make([]Block, maxChain+1))); got != maxChain {
		t.Errorf("%d blocks, want %d", got, maxChain)
	}
}
