package art

import "github.com/muratcanozdemir/data_structures/capstone/telemetry"

var (
	resizes   = telemetry.NewCounter("art_node_resizes_total", "Inner nodes replaced by a larger or smaller kind, by direction.", "direction")
	splits    = telemetry.NewCounter("art_prefix_splits_total", "Compressed paths cut in two by a key that leaves them.")
	collapses = telemetry.NewCounter("art_path_collapses_total", "Inner nodes with one way on removed, their path joined to the child's.")
)
