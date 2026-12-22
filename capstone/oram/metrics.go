package oram

import "github.com/muratcanozdemir/data_structures/capstone/telemetry"

var accesses = telemetry.NewCounter("oram_accesses_total", "Blocks read or written, including those of position maps.")
