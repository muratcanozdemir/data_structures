package group

import "github.com/muratcanozdemir/data_structures/capstone/telemetry"

var (
	executions = telemetry.NewOperation("group_execute", "Commands replicated through Raft and applied.")
	leaders    = telemetry.NewCounter("group_leader_changes_total", "Changes of leader a node has seen.", "node", "group")
	leading    = telemetry.NewGauge("group_is_leader", "Whether a node leads a group.", "node", "group")
)
