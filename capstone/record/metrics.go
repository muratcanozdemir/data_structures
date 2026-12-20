package record

import "github.com/muratcanozdemir/data_structures/capstone/telemetry"

var (
	appends = telemetry.NewOperation("record_appends", "Records appended to a log and synced.")
	damaged = telemetry.NewCounter("record_damaged_total", "Sealed files refused as damaged.")
)
