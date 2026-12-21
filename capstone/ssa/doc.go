// Package ssa is the middle and back of a compiler. A program is a graph of
// basic blocks in static single assignment form, in which every value is
// computed in exactly one place, and where paths meet a phi says which value
// came in. The form is built as the program is read (Braun and others, 2013),
// improved by passes that fold constants, share what is computed twice and
// drop what nothing uses, and turned into code for the zkvm by giving values
// registers, by colouring the graph of which are needed at the same time
// (Chaitin, 1982; Briggs, 1994), with what does not fit kept in memory.
//
// The front end is zkc's: see zkc.Optimized.
package ssa
