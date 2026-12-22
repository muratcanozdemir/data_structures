package mqops

import "github.com/muratcanozdemir/data_structures/capstone/telemetry"

var (
	stored  = telemetry.NewCounter("mqops_stored_messages_total", "Messages a message store has taken in.")
	answers = telemetry.NewCounter("mqops_answers_total", "Answers that went through a smart proxy.")
	probes  = telemetry.NewOperation("mqops_probes", "Test messages sent and checked.")
)
