package persist

import "github.com/muratcanozdemir/data_structures/capstone/telemetry"

var (
	allocs = telemetry.NewCounter("persist_nodes_allocated_total", "Nodes allocated by updates, by structure.", "structure")
	steals = telemetry.NewCounter("persist_nodes_reused_total", "Nodes a builder changed in place instead of copying.")
)

// Allocated is the number of nodes that updates have made so far, of a
// structure: "map" or "seq". Two readings, before and after, tell what an
// operation cost.
func Allocated(structure string) float64 { return allocs.Value(structure) }
