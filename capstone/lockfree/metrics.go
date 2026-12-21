package lockfree

import "github.com/muratcanozdemir/data_structures/capstone/telemetry"

var (
	retries   = telemetry.NewCounter("lockfree_cas_retries_total", "Compare-and-swaps that lost to another goroutine and were tried again.", "structure")
	reclaimed = telemetry.NewCounter("lockfree_nodes_reclaimed_total", "Retired nodes that no goroutine was reading, and so could be reused.", "structure")
)
