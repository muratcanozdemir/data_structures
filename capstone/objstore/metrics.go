package objstore

import "github.com/muratcanozdemir/data_structures/capstone/telemetry"

var (
	scrubs   = telemetry.NewOperation("objstore_scrubs", "Scrubs of stored shards.")
	rebuilds = telemetry.NewOperation("objstore_rebuilds", "Shards rebuilt from the others.")
	fetches  = telemetry.NewOperation("objstore_shard_fetches", "Shards fetched from a node.")
)
