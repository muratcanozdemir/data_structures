package zkvm

import "github.com/muratcanozdemir/data_structures/capstone/telemetry"

var (
	proofs        = telemetry.NewOperation("zkvm_proofs", "Proofs made.")
	verifications = telemetry.NewOperation("zkvm_verifications", "Proofs checked.")
)
