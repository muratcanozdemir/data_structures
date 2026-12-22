package quicmux

import "github.com/muratcanozdemir/data_structures/capstone/telemetry"

var resent = telemetry.NewCounter("quicmux_resent_total", "Pieces of streams sent again.")
