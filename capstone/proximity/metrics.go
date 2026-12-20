package proximity

import "github.com/muratcanozdemir/data_structures/capstone/telemetry"

var (
	nearby = telemetry.NewOperation("proximity_nearby", "Searches for places nearby.")
	routes = telemetry.NewOperation("proximity_routes", "Routes computed.")
)
