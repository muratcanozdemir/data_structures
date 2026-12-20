package ledger

import "github.com/muratcanozdemir/data_structures/capstone/telemetry"

var (
	proofs    = telemetry.NewOperation("ledger_proofs", "Batches of transfers proved.")
	syncs     = telemetry.NewOperation("ledger_reader_syncs", "A reader catching up and checking.")
	transfers = telemetry.NewOperation("ledger_transfers", "Transfers a replica ordered.")
)
