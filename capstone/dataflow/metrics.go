package dataflow

import "github.com/muratcanozdemir/data_structures/capstone/telemetry"

var (
	steps  = telemetry.NewCounter("dataflow_steps_total", "Steps a graph has taken.")
	worked = telemetry.NewCounter("dataflow_records_total", "Records that operators have taken in.")
)
