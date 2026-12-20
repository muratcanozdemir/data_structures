package backoff

import "github.com/muratcanozdemir/data_structures/capstone/telemetry"

var waits = telemetry.NewCounter("backoff_waits_total", "Waits chosen before a retry.")
