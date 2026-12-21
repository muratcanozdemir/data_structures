package spanner

import "github.com/muratcanozdemir/data_structures/capstone/telemetry"

var (
	wounded    = telemetry.NewCounter("spanner_wounds_total", "Transactions aborted by an older one that wanted a lock they held.")
	txns       = telemetry.NewCounter("spanner_transactions_total", "Read-write transactions, by how they ended.", "result")
	commitWait = telemetry.NewHistogram("spanner_commit_wait_seconds", "How long a committed transaction waited for its timestamp to be certainly past.")
	reads      = telemetry.NewCounter("spanner_snapshot_reads_total", "Reads of the past, by whether the replica could answer at once.", "ready")
	resolved   = telemetry.NewCounter("spanner_resolutions_total", "Transactions finished by someone other than their coordinator, by outcome.", "outcome")
)
