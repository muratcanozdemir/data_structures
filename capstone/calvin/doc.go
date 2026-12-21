// Package calvin is a database in the manner of Calvin (Thomson, Diamond,
// Weng, Ren, Shao and Abadi, 2012): it agrees on the order of its
// transactions before it runs any of them, and then runs them in that order
// everywhere. Because the order is fixed and the transactions are
// deterministic, every replica reaches the same state with no talk between
// replicas about the work, and the partitions of one replica need no two-phase
// commit: each partition knows, from the order alone, what the others will do.
//
// There are three layers. The sequencers batch the transactions their clients
// send and put each batch in a replicated log (a Raft group, from package
// raft); the log's order is the order of the database. The scheduler of each
// partition takes the transactions of the log in order and asks for their
// locks in that order, so that two transactions that conflict run in the order
// of the log and the rest run side by side. The storage layer is a map.
//
// A transaction says in advance which keys it reads and which it writes. A
// transaction that cannot say, because it must read one key to learn which it
// wants, is run in two steps (optimistic lock location prediction): a plain
// read makes the plan, the transaction checks the plan under its locks, and if
// the data changed it aborts, in the same way everywhere, and is planned again.
//
// The cluster runs in one process on a simulated network and clock, so that a
// run can be repeated and the replicas compared. There is no authentication or
// TLS: run nothing like it on an open network.
package calvin
