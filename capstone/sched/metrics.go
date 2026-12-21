package sched

import "github.com/muratcanozdemir/data_structures/capstone/telemetry"

var (
	tasks  = telemetry.NewCounter("sched_tasks_total", "Tasks run, by where the worker found them: its own deque, the shared queue, or another worker's deque.", "from")
	steals = telemetry.NewCounter("sched_steal_attempts_total", "Tries to take a task from another worker's deque, by what they found.", "result")
	parks  = telemetry.NewCounter("sched_parks_total", "Times a worker found nothing anywhere and went to sleep.")
)
