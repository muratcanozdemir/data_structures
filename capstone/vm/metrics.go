package vm

import "github.com/muratcanozdemir/data_structures/capstone/telemetry"

var (
	runs         = telemetry.NewCounter("vm_runs_total", "Programs run, by how they ended.", "result")
	instructions = telemetry.NewCounter("vm_instructions_total", "Instructions executed.")
)
