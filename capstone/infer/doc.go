// Package infer finds the types of programs in a small functional language
// without being told any, by the method of Hindley (1969) and Milner (1978),
// and runs them.
//
// The language has integers, booleans, pairs, lists, functions, let and let
// rec. What a let defines may be used at more than one type: the identity
// function is int -> int in one place and bool -> bool in another. What a
// function takes as an argument may not. Every program that has a type has a
// most general one, and Check finds it.
//
// A program that passes Check never applies a number, adds a list, or takes the
// head of a boolean when run. It may still divide by zero, take the head of an
// empty list, or not stop.
package infer
