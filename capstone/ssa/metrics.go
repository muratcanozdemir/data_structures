package ssa

import "github.com/muratcanozdemir/data_structures/capstone/telemetry"

var (
	compiles = telemetry.NewCounter("ssa_compiles_total", "Functions turned into assembly.")
	spilled  = telemetry.NewCounter("ssa_spills_total", "Values that had to be kept in memory.")
)
