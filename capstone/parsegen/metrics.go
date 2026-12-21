package parsegen

import "github.com/muratcanozdemir/data_structures/capstone/telemetry"

var parses = telemetry.NewCounter("parsegen_parses_total", "Inputs parsed, by method and outcome.", "method", "result")
