// Package mpc shares secrets among parties and computes with them while they
// stay shared.
//
// Shamir's scheme (1979) makes a secret the constant of a random polynomial of
// degree t and gives each party one point of it. Any t+1 points give the
// polynomial back, and t of them say nothing about the secret. The protocol of
// Ben-Or, Goldwasser and Wigderson (1988) adds and multiplies such secrets, so
// that parties learn the result of a computation on all their inputs and
// nothing else, as long as no more than t of them pool what they saw.
//
// The parties follow the protocol and only try to learn more than they should
// (they are "semi-honest"), except that a wrong share sent when a result is
// opened is corrected. It is not for protecting anything.
package mpc
