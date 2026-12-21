package pregel

import "github.com/muratcanozdemir/data_structures/capstone/telemetry"

var (
	supersteps = telemetry.NewCounter("pregel_supersteps_total", "Supersteps run.")
	messages   = telemetry.NewCounter("pregel_messages_total", "Messages sent by vertices.")
	recoveries = telemetry.NewCounter("pregel_recoveries_total", "Times a lost worker sent all of them back to a checkpoint.")
)
