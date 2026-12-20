package zkc

import "github.com/muratcanozdemir/data_structures/capstone/telemetry"

var (
	builds = telemetry.NewOperation("zkc_builds", "Programs compiled.")
)
