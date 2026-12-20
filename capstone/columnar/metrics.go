package columnar

import "github.com/muratcanozdemir/data_structures/capstone/telemetry"

var (
	scans   = telemetry.NewOperation("columnar_queries", "Queries of the column store.")
	skipped = telemetry.NewCounter("columnar_chunks_skipped_total", "Chunks ruled out without being read.")
)
