package paxos

import "github.com/muratcanozdemir/data_structures/capstone/telemetry"

var campaigns = telemetry.NewCounter("paxos_campaigns_total", "Attempts to become the leader.")
