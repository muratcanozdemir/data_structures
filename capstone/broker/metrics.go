package broker

import "github.com/muratcanozdemir/data_structures/capstone/telemetry"

var commands = telemetry.NewCounter("broker_commands_total", "Commands proposed to a partition or the coordinator.", "result")
