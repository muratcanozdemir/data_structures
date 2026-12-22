package transform

import "github.com/muratcanozdemir/data_structures/capstone/telemetry"

var transformed = telemetry.NewCounter("transform_messages_total", "Messages a transform took.", "tool", "result")

// count notes how a tool fared with a message.
func count(tool string, err error) {
	result := "ok"
	if err != nil {
		result = "error"
	}
	transformed.Inc(tool, result)
}
