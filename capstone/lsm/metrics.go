package lsm

import "github.com/muratcanozdemir/data_structures/capstone/telemetry"

var (
	flushes     = telemetry.NewOperation("lsm_flushes", "Memtables written out as tables.")
	compactions = telemetry.NewOperation("lsm_compactions", "Compactions of tables.")
)
