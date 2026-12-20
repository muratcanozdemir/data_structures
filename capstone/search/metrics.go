package search

import "github.com/muratcanozdemir/data_structures/capstone/telemetry"

var (
	crawls  = telemetry.NewOperation("search_crawls", "Crawls.")
	fetches = telemetry.NewOperation("search_fetches", "Pages the crawler fetched.")
	builds  = telemetry.NewOperation("search_builds", "Index builds.")
	queries = telemetry.NewOperation("search_queries", "Searches by keyword.")
	nearest = telemetry.NewOperation("search_nearest", "Searches by meaning.")
)
