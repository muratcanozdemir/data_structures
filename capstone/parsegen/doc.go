// Package parsegen makes parsers from context-free grammars, in two ways.
//
// An LALR(1) table (DeRemer, 1969) parses in one pass, left to right, deciding
// each step from the state it is in and the next token. Not every grammar has
// one: where two steps are possible there is a conflict, which is reported, or
// settled by declarations of precedence. This is what yacc does.
//
// Earley's algorithm (1970) parses with any context-free grammar, ambiguous
// ones included, by keeping every possibility. It takes time linear in the
// input for most grammars used in practice and cubic at worst.
package parsegen
