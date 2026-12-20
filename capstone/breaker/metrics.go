package breaker

import "github.com/muratcanozdemir/data_structures/capstone/telemetry"

var (
	opened   = telemetry.NewCounter("breaker_opened_total", "Times a circuit breaker opened.")
	refusals = telemetry.NewCounter("breaker_refused_total", "Calls refused by an open circuit breaker.")
)
