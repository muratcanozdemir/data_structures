package gateway

import "github.com/muratcanozdemir/data_structures/capstone/telemetry"

var (
	limited = telemetry.NewCounter("gateway_rate_limited_total", "Requests over their client's limit.")
	cacheOf = telemetry.NewCounter("gateway_cache_total", "Cacheable requests, by whether the cache answered.", "result")
	refused = telemetry.NewCounter("gateway_refused_total", "Requests turned away before their upstream.", "reason")
)
