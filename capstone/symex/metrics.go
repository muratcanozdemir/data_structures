package symex

import "github.com/muratcanozdemir/data_structures/capstone/telemetry"

var (
	paths   = telemetry.NewCounter("symex_paths_total", "Paths followed to their end, by how they ended.", "end")
	queries = telemetry.NewCounter("symex_queries_total", "Questions put to the solver, by the answer.", "result")
)
