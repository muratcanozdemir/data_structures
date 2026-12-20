package rudp

import "github.com/muratcanozdemir/data_structures/capstone/telemetry"

var (
	dials       = telemetry.NewOperation("rudp_dials", "Connections dialled.")
	retransmits = telemetry.NewCounter("rudp_retransmitted_segments_total", "Segments sent again.")
)
