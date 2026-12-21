package vmem

import "github.com/muratcanozdemir/data_structures/capstone/telemetry"

var (
	xlat       = telemetry.NewCounter("vmem_translations_total", "Addresses translated, by how: a hit in the TLB, or a walk of the page table.", "how")
	faultCount = telemetry.NewCounter("vmem_faults_total", "Page faults, by kind: zero fill, swap in, copy on write, or a refusal.", "kind")
	swapCount  = telemetry.NewCounter("vmem_swap_total", "Pages moved between memory and swap, by direction, and clean pages dropped for there being a copy.", "dir")
)
