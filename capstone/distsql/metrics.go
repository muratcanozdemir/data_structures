package distsql

import "github.com/muratcanozdemir/data_structures/capstone/telemetry"

var (
	commits = telemetry.NewOperation("distsql_commits", "Distributed transactions committed or refused.")
	settled = telemetry.NewCounter("distsql_locks_settled_total", "Locks of other transactions that were settled.")
)
