// Package autograd computes the gradients of a calculation from the
// calculation itself, and uses them to train a small transformer: the other
// half of what package minilm does, which only runs one.
//
// Every operation notes, as it is done, how a change in its result comes from
// changes in its operands. Going back through those notes from a single number,
// the loss, gives how that number changes with every parameter, for about the
// price of computing it once: reverse-mode automatic differentiation.
package autograd
