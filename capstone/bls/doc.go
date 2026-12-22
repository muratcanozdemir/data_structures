// Package bls is the signatures of Boneh, Lynn and Shacham (2001), which rest
// on a pairing: a function of two points of an elliptic curve that is linear in
// each. From that one property follow signatures that add up, many into one,
// and keys that can be split so that any t+1 of n holders sign for all, with
// the key itself never put together.
//
// The curve is the supersingular y^2 = x^3 + x, and the pairing Tate's, as in
// Boneh and Franklin's encryption (2001). It is for learning: math/big takes
// time that depends on the secrets, and the sizes are those of another decade.
package bls
