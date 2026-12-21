// Package epaxos is Egalitarian Paxos (Moraru, Andersen and Kaminsky, 2013):
// state machine replication with no leader. Any replica may order a command.
// It asks the others which commands interfere with it, and if a large enough
// quorum agrees with what it proposed, the command is committed after one
// round trip; if not, a round of ordinary Paxos settles the matter. What is
// agreed is not a place in one log but the command's dependencies, and every
// replica runs the commands in an order it computes from them.
//
// Each replica has a row of instances. Two commands interfere if they have the
// same key. A dependency is written as one number for each row: the command
// comes after every command on its key in that row up to that slot.
//
// Recovery, which finishes the commands of a replica that stopped, follows the
// paper with one change: a replica remembers whether the attributes it holds
// are exactly those that the command's own replica proposed. Only such copies
// can have been part of a fast quorum, so a recovery has at most one value
// that may already be committed. The paper's recovery has been shown to be
// wrong in a rare case (Sutra, 2019); this one is tested by random faults and
// is not proved.
//
// The cluster runs in one process on a simulated network and clock, so that a
// run can be repeated. A replica's log survives a crash, as if it were synced
// before every message; it is not written to disk. There is no authentication
// or TLS: run nothing like it on an open network.
package epaxos
