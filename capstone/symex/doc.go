// Package symex runs zkvm programs on values that are not yet known. An input or
// a secret is 32 unknown bits, and every register holds a formula over them. A
// branch whose way depends on the unknowns is taken both ways, each under the
// condition that leads there, and a SAT solver says which conditions can hold.
//
// That answers questions about all runs at once: which secrets make a program
// say yes, whether an input can make it fail, whether two programs differ.
package symex
