package bftkv

import "github.com/muratcanozdemir/data_structures/capstone/telemetry"

var (
	requests = telemetry.NewOperation("bftkv_client_requests", "Requests a client made of the replicas.")
	commands = telemetry.NewOperation("bftkv_commands", "Commands a replica ordered for a client.")
)
