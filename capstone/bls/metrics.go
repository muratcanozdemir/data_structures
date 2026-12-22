package bls

import "github.com/muratcanozdemir/data_structures/capstone/telemetry"

var pairings = telemetry.NewCounter("bls_pairings_total", "Pairings computed.")
