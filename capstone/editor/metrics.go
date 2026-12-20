package editor

import "github.com/muratcanozdemir/data_structures/capstone/telemetry"

var (
	exchanges = telemetry.NewOperation("editor_exchanges", "Exchanges of changes with a browser or a server.")
	rounds    = telemetry.NewOperation("editor_gossip_rounds", "Gossip rounds between servers.")
)
