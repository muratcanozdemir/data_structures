package mq

import "github.com/muratcanozdemir/data_structures/capstone/telemetry"

var (
	polls   = telemetry.NewOperation("mq_polls", "Rounds of a consumer: reading, handling and committing.")
	handled = telemetry.NewCounter("mq_messages_total", "Messages a consumer took from its topic.", "outcome")
)
