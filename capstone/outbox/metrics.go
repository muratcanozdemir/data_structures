package outbox

import "github.com/muratcanozdemir/data_structures/capstone/telemetry"

var deadLetters = telemetry.NewCounter("outbox_dead_letters_total", "Messages to peers that could not be delivered.", "reason")
