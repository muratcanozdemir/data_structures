package telemetry

import (
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
)

// Report writes the spans and metrics to standard error if the environment
// variable CAPSTONE_TELEMETRY is set. A command defers it.
func Report() {
	if os.Getenv("CAPSTONE_TELEMETRY") != "" {
		write(os.Stderr)
	}
}

// write prints each trace as a tree, then the metrics without their buckets.
func write(w io.Writer) {
	spans := Spans()
	slices.SortStableFunc(spans, func(a, b SpanData) int { return a.Start.Compare(b.Start) })
	known := map[string]bool{}
	for _, s := range spans {
		known[s.ID] = true
	}
	children := map[string][]SpanData{}
	for _, s := range spans {
		parent := s.Parent
		if !known[parent] {
			parent = ""
		}
		children[parent] = append(children[parent], s)
	}
	var tree func(parent, indent string)
	tree = func(parent, indent string) {
		for _, s := range children[parent] {
			fmt.Fprintf(w, "%s%s %v", indent, s.Name, s.Duration)
			if s.Error != "" {
				fmt.Fprintf(w, " error=%q", s.Error)
			}
			fmt.Fprintln(w)
			tree(s.ID, indent+"  ")
		}
	}
	tree("", "")

	var text strings.Builder
	WriteMetrics(&text)
	for line := range strings.Lines(text.String()) {
		if !strings.HasPrefix(line, "#") && !strings.Contains(line, `le="`) {
			io.WriteString(w, line)
		}
	}
}
