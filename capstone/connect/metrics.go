package connect

import "github.com/muratcanozdemir/data_structures/capstone/telemetry"

var moved = telemetry.NewCounter("connect_messages_total", "Messages taken to or from the broker.", "way")
