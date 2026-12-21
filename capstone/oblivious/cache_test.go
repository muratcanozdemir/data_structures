package oblivious

import "testing"

func TestCacheCountsBlocks(t *testing.T) {
	c := NewCache(4, 16) // four blocks of four words
	for i := 0; i < 40; i++ {
		c.Touch(i)
	}
	if c.Misses() != 10 || c.Hits() != 30 {
		t.Fatalf("a scan of 40 words: %d misses, %d hits", c.Misses(), c.Hits())
	}
	c.Reset()
	for i := 36; i < 40; i++ { // the last block is still there
		c.Touch(i)
	}
	if c.Misses() != 0 || c.Hits() != 4 {
		t.Fatalf("after a reset, in the last block: %d misses, %d hits", c.Misses(), c.Hits())
	}
}

func TestCacheDropsTheLeastRecentlyUsed(t *testing.T) {
	c := NewCache(1, 3)
	for _, a := range []int{1, 2, 3, 1, 4} { // 2 is the oldest when 4 comes
		c.Touch(a)
	}
	c.Reset()
	c.Touch(1)
	c.Touch(3)
	c.Touch(4)
	if c.Misses() != 0 {
		t.Fatalf("%d misses on what should be held", c.Misses())
	}
	c.Touch(2)
	if c.Misses() != 1 {
		t.Fatal("the oldest block was not dropped")
	}
}

func TestNilCacheCountsNothing(t *testing.T) {
	var c *Cache
	c.Touch(5)
}
