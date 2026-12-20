package lab

import "github.com/muratcanozdemir/data_structures/capstone/telemetry"

var checked = telemetry.NewCounter("lab_histories_checked_total", "Histories checked for linearizability.", "result")
