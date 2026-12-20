package sigma

import "github.com/muratcanozdemir/data_structures/capstone/telemetry"

var (
	transfers     = telemetry.NewOperation("sigma_transfers", "Hidden transfers made.")
	verifications = telemetry.NewOperation("sigma_verifications", "Hidden transfers checked.")
)
