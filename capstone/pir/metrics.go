package pir

import "github.com/muratcanozdemir/data_structures/capstone/telemetry"

var queries = telemetry.NewCounter("pir_answers_total", "Queries answered, by scheme.", "scheme")
