// Package lru is a fixed-size map that evicts the least recently used entry.
package lru

import "container/list"

type entry[K comparable, V any] struct {
	key   K
	value V
}

// Cache is not safe for concurrent use.
type Cache[K comparable, V any] struct {
	capacity int
	order    *list.List // front is most recently used
	entries  map[K]*list.Element
}

// New returns a cache holding at most capacity entries.
func New[K comparable, V any](capacity int) *Cache[K, V] {
	return &Cache[K, V]{max(1, capacity), list.New(), map[K]*list.Element{}}
}

// Get returns the value for key and marks it used.
func (c *Cache[K, V]) Get(key K) (value V, ok bool) {
	element, ok := c.entries[key]
	if !ok {
		return value, false
	}
	c.order.MoveToFront(element)
	return element.Value.(*entry[K, V]).value, true
}

// Put stores a value, evicting the oldest entry if the cache is full.
func (c *Cache[K, V]) Put(key K, value V) {
	if element, ok := c.entries[key]; ok {
		element.Value.(*entry[K, V]).value = value
		c.order.MoveToFront(element)
		return
	}
	if len(c.entries) == c.capacity {
		oldest := c.order.Back()
		c.order.Remove(oldest)
		delete(c.entries, oldest.Value.(*entry[K, V]).key)
	}
	c.entries[key] = c.order.PushFront(&entry[K, V]{key, value})
}

// Len returns the number of entries.
func (c *Cache[K, V]) Len() int { return len(c.entries) }
