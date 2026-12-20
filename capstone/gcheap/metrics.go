package gcheap

import "github.com/muratcanozdemir/data_structures/capstone/telemetry"

var (
	collections = telemetry.NewOperation("gcheap_collections", "Garbage collections.")
	freed       = telemetry.NewCounter("gcheap_objects_freed_total", "Objects freed by collection.")
)
