package stream

import "github.com/muratcanozdemir/data_structures/capstone/telemetry"

var (
	steps   = telemetry.NewOperation("stream_steps", "Rounds of reading and processing.")
	flushes = telemetry.NewOperation("stream_flushes", "Results written and checkpoints taken.")
	readIn  = telemetry.NewCounter("stream_messages_read_total", "Messages read from the input.")
)
