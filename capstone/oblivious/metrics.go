package oblivious

import "github.com/muratcanozdemir/data_structures/capstone/telemetry"

var (
	lookups    = telemetry.NewCounter("oblivious_lookups_total", "Lookups, by layout of the tree.", "layout")
	misses     = telemetry.NewCounter("oblivious_cache_misses_total", "Blocks fetched by the simulated cache.")
	moves      = telemetry.NewCounter("oblivious_pma_moves_total", "Elements written by the packed-memory array while making room.")
	rebalances = telemetry.NewCounter("oblivious_pma_rebalances_total", "Windows of the packed-memory array spread out again.")
	resizes    = telemetry.NewCounter("oblivious_pma_resizes_total", "Times the packed-memory array doubled or halved.")
)
