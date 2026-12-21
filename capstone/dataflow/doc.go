// Package dataflow keeps the answers to queries up to date as their input
// changes, doing work for what changed and not for all there is.
//
// What flows between operators is a change: records with a count, positive for
// added and negative for taken away (a Z-set, in the words of DBSP; Budiu and
// others, 2023). Each operator turns a change of its input into the change of
// its output, keeping what it needs of the past to do so. A program builds a
// graph of operators, feeds changes into its inputs, and calls Step, after
// which every output is what the query would give if run afresh.
//
// Iterate keeps a fixed point, such as the nodes that can be reached in a
// graph, under additions and removals: it has one copy of the body of the loop
// for each round, each maintained like any other operator. That costs memory in
// proportion to the number of rounds; differential dataflow (McSherry and
// others, 2013) keeps only the differences between rounds.
//
// A graph runs in one goroutine. It is not safe to use it from more.
package dataflow
