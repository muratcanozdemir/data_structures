package kademlia

import "github.com/muratcanozdemir/data_structures/capstone/telemetry"

var (
	lookups = telemetry.NewCounter("kademlia_lookups_total", "Iterative lookups, by what they were for.", "for")
	queries = telemetry.NewCounter("kademlia_queries_total", "Requests sent between nodes.")
	evicted = telemetry.NewCounter("kademlia_evictions_total", "Contacts dropped from a routing table for not answering.")
)
