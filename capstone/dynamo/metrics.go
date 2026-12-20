package dynamo

import "github.com/muratcanozdemir/data_structures/capstone/telemetry"

var (
	puts  = telemetry.NewOperation("dynamo_puts", "Writes coordinated.")
	gets  = telemetry.NewOperation("dynamo_gets", "Reads coordinated.")
	syncs = telemetry.NewOperation("dynamo_syncs", "Anti-entropy rounds with a peer.")
)
