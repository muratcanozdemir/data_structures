package calvin

import "github.com/muratcanozdemir/data_structures/capstone/telemetry"

var (
	txns     = telemetry.NewCounter("calvin_transactions_total", "Transactions run by a replica's partitions, by how they ended.", "result")
	batches  = telemetry.NewCounter("calvin_batches_total", "Batches the sequencers put in the log.")
	remote   = telemetry.NewCounter("calvin_remote_reads_total", "Messages that carry the values a partition read to the partitions that need them.")
	lockWait = telemetry.NewCounter("calvin_lock_waits_total", "Transactions that had to wait for a lock held by an earlier one.")
	restarts = telemetry.NewCounter("calvin_restarts_total", "Planned transactions that found their plan out of date and were planned again.")
)
