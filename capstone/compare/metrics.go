package compare

import "github.com/muratcanozdemir/data_structures/capstone/telemetry"

var (
	partitions = telemetry.NewOperation("compare_runs", "Comparisons of the two stores under a partition.")
	layouts    = telemetry.NewOperation("compare_layouts", "Comparisons of the row and column stores.")
)
