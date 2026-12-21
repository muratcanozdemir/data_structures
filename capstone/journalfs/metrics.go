package journalfs

import "github.com/muratcanozdemir/data_structures/capstone/telemetry"

var (
	commits  = telemetry.NewCounter("journalfs_commits_total", "Transactions committed to a journal, by mode.", "mode")
	replayed = telemetry.NewCounter("journalfs_replayed_total", "Transactions found whole in the journal at a mount and applied again.")
	repairs  = telemetry.NewCounter("journalfs_fsck_problems_total", "Faults that a check of the whole filesystem found, by whether it mended them.", "mended")
)
