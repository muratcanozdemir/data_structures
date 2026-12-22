// Package pir fetches a record from a database without telling the server which
// one: private information retrieval.
//
// It does so in two ways. With two servers that do not talk to each other, each
// is sent a random choice of records to XOR together, and neither learns
// anything, whatever it can compute (Chor, Goldreich, Kushilevitz and Sudan,
// 1995). With one server, the choice is sent encrypted, under the homomorphic
// scheme of package bfv (after Kushilevitz and Ostrovsky, 1997).
//
// Either way the server must touch every record: one it skipped would be one it
// knew was not wanted.
package pir
