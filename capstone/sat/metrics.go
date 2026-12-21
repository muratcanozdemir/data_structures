package sat

import "github.com/muratcanozdemir/data_structures/capstone/telemetry"

var (
	conflicts = telemetry.NewCounter("sat_conflicts_total", "Conflicts the solver ran into, each of which taught it a clause.")
	decisions = telemetry.NewCounter("sat_decisions_total", "Values the solver guessed.")
	restarts  = telemetry.NewCounter("sat_restarts_total", "Times the solver dropped its guesses and began again, keeping what it learned.")
	solves    = telemetry.NewCounter("sat_solves_total", "Calls to Solve, by what they found.", "result")
)

func publish(before, after Stats) {
	conflicts.Add(float64(after.Conflicts - before.Conflicts))
	decisions.Add(float64(after.Decisions - before.Decisions))
	restarts.Add(float64(after.Restarts - before.Restarts))
}
