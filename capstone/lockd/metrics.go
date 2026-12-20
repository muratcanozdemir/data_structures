package lockd

import "github.com/muratcanozdemir/data_structures/capstone/telemetry"

var (
	commands = telemetry.NewOperation("lockd_commands", "Lock commands run through Paxos.")
)
