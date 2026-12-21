// Package kademlia is a distributed hash table (Maymounkov and Mazières,
// 2002). Nodes and keys share one space of 160-bit identifiers, and the
// distance between two of them is their exclusive or. A value lives on the k
// nodes closest to its key. No node knows all the others: each keeps a few
// contacts for every distance, more of the near than of the far, and finds any
// identifier by asking nodes that are ever closer to it, in a number of rounds
// that grows with the logarithm of the size of the network.
//
// The nodes run in one process on a simulated network and clock, so that a run
// can be repeated. Time passes only while a call is being made, or in Run.
// Nodes are honest: nothing here resists a node that lies, or one that makes
// up identifiers to surround a key. There is no authentication or TLS: run
// nothing like it on an open network.
package kademlia
