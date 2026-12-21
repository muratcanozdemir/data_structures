package epaxos

import "github.com/muratcanozdemir/data_structures/capstone/telemetry"

var (
	commits    = telemetry.NewCounter("epaxos_commits_total", "Commands committed by the replica that led them, by the path they took.", "path")
	recoveries = telemetry.NewCounter("epaxos_recoveries_total", "Recoveries started for an instance that did not finish.")
	outcomes   = telemetry.NewCounter("epaxos_recovery_outcomes_total", "What a recovery did with the instance.", "outcome")
)
