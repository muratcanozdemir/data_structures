package translog

import "github.com/muratcanozdemir/data_structures/capstone/telemetry"

var (
	adds         = telemetry.NewOperation("translog_adds", "Entries added to the log.")
	publications = telemetry.NewOperation("translog_publications", "Heads published to the witnesses.")
	cosigns      = telemetry.NewOperation("translog_cosigns", "Heads a witness was asked to cosign.")
)
