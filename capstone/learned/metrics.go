package learned

import "github.com/muratcanozdemir/data_structures/capstone/telemetry"

var (
	lookups = telemetry.NewCounter("learned_lookups_total", "Lookups, by kind of index.", "index")
	probes  = telemetry.NewCounter("learned_probes_total", "Keys compared during lookups, by kind of index.", "index")
	merges  = telemetry.NewCounter("learned_merges_total", "Buffers merged into a rebuilt index.")
)
