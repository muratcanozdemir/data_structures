package stm

import "github.com/muratcanozdemir/data_structures/capstone/telemetry"

var (
	commits = telemetry.NewCounter("stm_commits_total", "Transactions that finished, by whether they wrote.", "kind")
	aborts  = telemetry.NewCounter("stm_aborts_total", "Attempts thrown away and run again, by where the conflict was seen: a read, taking a lock at commit, or checking the reads at commit.", "where")
	waits   = telemetry.NewCounter("stm_retry_waits_total", "Transactions that called Retry, by whether they slept or found at once that what they read had changed.", "result")
)

// Stats are the totals of work so far in this process. Counts of events and
// not times, so that they mean the same on a busy machine.
type Stats struct {
	Commits, ReadOnly            int // transactions that wrote, and that did not
	ReadConflicts, LockConflicts int // attempts abandoned at a read, and while taking locks
	Invalid                      int // attempts abandoned when the reads were checked at commit
	Slept, Woken                 int // Retry calls that went to sleep, and that found a change at once
}

// Counts reads the totals. They only rise, so the work of one job is the
// difference of two readings.
func Counts() Stats {
	return Stats{
		Commits:       int(commits.Value("write")),
		ReadOnly:      int(commits.Value("read")),
		ReadConflicts: int(aborts.Value("read")),
		LockConflicts: int(aborts.Value("lock")),
		Invalid:       int(aborts.Value("validate")),
		Slept:         int(waits.Value("slept")),
		Woken:         int(waits.Value("changed")),
	}
}
