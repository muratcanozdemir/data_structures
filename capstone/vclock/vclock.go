// Package vclock implements vector clocks.
package vclock

import "maps"

// Clock maps a node to the number of events seen from it.
type Clock map[string]uint64

// Dot names one event: the Counter-th write coordinated by Node.
type Dot struct {
	Node    string
	Counter uint64
}

// Covers reports whether the event named by d is in the clock's past.
func (c Clock) Covers(d Dot) bool { return c[d.Node] >= d.Counter }

// Merge returns the least clock that is after both, changing neither.
func (c Clock) Merge(other Clock) Clock {
	out := Clock{}
	maps.Copy(out, c)
	for node, n := range other {
		out[node] = max(out[node], n)
	}
	return out
}

// With returns the clock that also includes d.
func (c Clock) With(d Dot) Clock { return c.Merge(Clock{d.Node: d.Counter}) }
