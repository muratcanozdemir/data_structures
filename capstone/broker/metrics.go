package broker

import "github.com/muratcanozdemir/data_structures/capstone/telemetry"

var commands = telemetry.NewCounter("broker_commands_total", "Commands proposed to a partition or the coordinator.", "result")

var moved = telemetry.NewCounter("broker_dead_letters_total", "Messages moved to the dead letter topic.", "reason")
