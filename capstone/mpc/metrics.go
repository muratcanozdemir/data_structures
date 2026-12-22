package mpc

import "github.com/muratcanozdemir/data_structures/capstone/telemetry"

var (
	rounds    = telemetry.NewCounter("mpc_rounds_total", "Rounds of messages between the parties.")
	elements  = telemetry.NewCounter("mpc_elements_sent_total", "Field elements sent between the parties.")
	corrected = telemetry.NewCounter("mpc_shares_corrected_total", "Wrong shares found and put right.")
)
