package workflow

import "github.com/muratcanozdemir/data_structures/capstone/telemetry"

var (
	runs  = telemetry.NewOperation("workflow_runs", "Runs of a workflow.")
	tasks = telemetry.NewCounter("workflow_tasks_total", "Tasks considered, by how they ended.", "status")
	ran   = telemetry.NewHistogram("workflow_task_seconds", "Time to consider and run a task.")
)
