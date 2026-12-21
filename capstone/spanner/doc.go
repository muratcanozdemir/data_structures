// Package spanner runs transactions across Raft groups in the way of Google's
// Spanner: with no central clock. A TrueTime clock says not what time it is but
// the interval that holds it, and a transaction that commits waits out the
// uncertainty, so that timestamps agree with real time, and a read can name a
// timestamp and be answered by any replica without a lock.
//
// Read-write transactions take locks, with wound-wait to avoid deadlock, and
// commit by two-phase commit across the groups they wrote; the decision is
// recorded in one of them, so that a coordinator that dies is replaced by
// whoever it is blocking. Where distsql hands out timestamps from one
// replicated oracle, nothing here is central.
//
// There is no authentication or TLS: run it only on a trusted network.
package spanner
