// Package trie finds the entries whose names start with a prefix.
package trie

import (
	"maps"
	"slices"
)

// Trie maps names to IDs. Several IDs may share a name.
type Trie struct {
	children map[rune]*Trie
	ids      []int
}

// Insert adds id under name.
func (t *Trie) Insert(name string, id int) {
	node := t
	for _, r := range name {
		next := node.children[r]
		if next == nil {
			if node.children == nil {
				node.children = map[rune]*Trie{}
			}
			next = &Trie{}
			node.children[r] = next
		}
		node = next
	}
	node.ids = append(node.ids, id)
}

// Complete returns up to limit IDs under prefix, in alphabetical order of name.
func (t *Trie) Complete(prefix string, limit int) []int {
	node := t
	for _, r := range prefix {
		if node = node.children[r]; node == nil {
			return nil
		}
	}
	var out []int
	var walk func(*Trie)
	walk = func(n *Trie) {
		out = append(out, n.ids...)
		for _, r := range slices.Sorted(maps.Keys(n.children)) {
			if len(out) >= limit {
				return
			}
			walk(n.children[r])
		}
	}
	walk(node)
	return out[:min(len(out), limit)]
}
