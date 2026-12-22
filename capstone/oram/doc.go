// Package oram hides which data a program reads and writes from whoever stores
// it: oblivious RAM. Encrypting the data hides what it says, but not that the
// same block is read again and again.
//
// It is Path ORAM (Stefanov and others, 2013). The store is a tree of small
// buckets. Every block is assigned to a random leaf and kept somewhere on the
// path from the root to it, and every access reads and rewrites a whole path,
// then assigns the block to a new random leaf. What the store sees is a string
// of independent random paths, whatever was done.
package oram
