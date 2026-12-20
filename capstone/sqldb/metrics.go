package sqldb

import "github.com/muratcanozdemir/data_structures/capstone/telemetry"

var (
	statements = telemetry.NewOperation("sqldb_statements", "SQL statements run.")
	commits    = telemetry.NewOperation("sqldb_commits", "Transactions committed or refused.")
)
