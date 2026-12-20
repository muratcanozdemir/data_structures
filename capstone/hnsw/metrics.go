package hnsw

import "github.com/muratcanozdemir/data_structures/capstone/telemetry"

var (
	adds     = telemetry.NewOperation("hnsw_adds", "Vectors added.")
	searches = telemetry.NewOperation("hnsw_searches", "Approximate searches.")
)
