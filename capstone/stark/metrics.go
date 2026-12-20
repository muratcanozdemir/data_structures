package stark

import "github.com/muratcanozdemir/data_structures/capstone/telemetry"

var (
	proofs        = telemetry.NewOperation("stark_proofs", "Proofs made.")
	verifications = telemetry.NewOperation("stark_verifications", "Proofs checked.")
)
