package autograd

import "github.com/muratcanozdemir/data_structures/capstone/telemetry"

var steps = telemetry.NewCounter("autograd_steps_total", "Steps of training.")
