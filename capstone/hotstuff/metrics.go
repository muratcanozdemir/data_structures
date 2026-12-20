package hotstuff

import "github.com/muratcanozdemir/data_structures/capstone/telemetry"

var (
	decided  = telemetry.NewCounter("hotstuff_blocks_committed_total", "Blocks a replica has committed.")
	timeouts = telemetry.NewCounter("hotstuff_timeouts_total", "Timeout messages accepted.")
)
