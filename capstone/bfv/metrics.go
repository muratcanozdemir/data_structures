package bfv

import "github.com/muratcanozdemir/data_structures/capstone/telemetry"

var operations = telemetry.NewCounter("bfv_operations_total", "Operations on ciphertexts.", "op")
