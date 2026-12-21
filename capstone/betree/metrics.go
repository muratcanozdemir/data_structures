package betree

import "github.com/muratcanozdemir/data_structures/capstone/telemetry"

var (
	flushes     = telemetry.NewCounter("betree_flushes_total", "Buffers emptied into a child.")
	splits      = telemetry.NewCounter("betree_splits_total", "Nodes split because they grew too big, by kind.", "kind")
	checkpoints = telemetry.NewOperation("betree_checkpoints", "Checkpoints: changed nodes written out and the head replaced.")
	compactions = telemetry.NewOperation("betree_compactions", "Compactions: the live nodes copied to a new file.")
)
