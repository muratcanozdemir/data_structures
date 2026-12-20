package modelcheck

import "github.com/muratcanozdemir/data_structures/capstone/telemetry"

var (
	statesVisited = telemetry.NewCounter("modelcheck_states_total", "Distinct states the model checker has reached.")
	violations    = telemetry.NewCounter("modelcheck_violations_total", "Invariants the model checker found broken.")
)
