package infer

import "github.com/muratcanozdemir/data_structures/capstone/telemetry"

var checks = telemetry.NewCounter("infer_checks_total", "Programs checked, by how it ended.", "result")
