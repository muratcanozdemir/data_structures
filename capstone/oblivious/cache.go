// Package oblivious has structures laid out to need few transfers between a
// small fast memory and a large slow one, without being told the size of either.
// A search tree in van Emde Boas order, a matrix transpose that halves its
// larger side, and a packed-memory array (an ordered file with gaps) are here,
// with the simulated cache that counts what they cost, in the model of Frigo,
// Leiserson, Prokop and Ramachandran (1999).
package oblivious

import "github.com/muratcanozdemir/data_structures/capstone/lru"

// Cache is the ideal cache of the model, for counting and not for caching: a
// fast memory of M words, in blocks of B words, that holds any M/B blocks and
// drops the least recently used when it needs room. A word is an address, and
// the structures say which they read. A nil *Cache counts nothing.
type Cache struct {
	block  int
	blocks *lru.Cache[int, struct{}]
	hits   int
	misses int
}

// NewCache returns a cache of cacheWords words in blocks of blockWords.
func NewCache(blockWords, cacheWords int) *Cache {
	blockWords = max(1, blockWords)
	return &Cache{block: blockWords, blocks: lru.New[int, struct{}](cacheWords / blockWords)}
}

// Touch reads the word at addr, and fetches its block if the cache has not got it.
func (c *Cache) Touch(addr int) {
	if c == nil {
		return
	}
	b := addr / c.block
	if _, ok := c.blocks.Get(b); ok {
		c.hits++
		return
	}
	c.misses++
	misses.Inc()
	c.blocks.Put(b, struct{}{})
}

// Misses is the number of blocks fetched so far.
func (c *Cache) Misses() int { return c.misses }

// Hits is the number of reads that found their block.
func (c *Cache) Hits() int { return c.hits }

// Reset starts the counts again and keeps what is in the cache, so that a
// measurement can follow a warm-up.
func (c *Cache) Reset() { c.hits, c.misses = 0, 0 }
