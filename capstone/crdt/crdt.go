// Package crdt implements state-based conflict-free counters.
package crdt

// GCounter only grows. Each node writes its own slot, and merging takes the
// larger of each.
type GCounter map[string]uint64

// Add increases node's own slot.
func (g GCounter) Add(node string, n uint64) { g[node] += n }

// Value is the total over all nodes.
func (g GCounter) Value() (total uint64) {
	for _, n := range g {
		total += n
	}
	return
}

// Merge folds other into g.
func (g GCounter) Merge(other GCounter) {
	for node, n := range other {
		g[node] = max(g[node], n)
	}
}

// PNCounter can also shrink, by counting decrements separately.
type PNCounter struct{ Up, Down GCounter }

// NewPNCounter returns a zero counter.
func NewPNCounter() PNCounter { return PNCounter{GCounter{}, GCounter{}} }

// Add changes the counter by delta on behalf of node.
func (p PNCounter) Add(node string, delta int64) {
	if delta >= 0 {
		p.Up.Add(node, uint64(delta))
	} else {
		p.Down.Add(node, uint64(-delta))
	}
}

// Value is increments minus decrements.
func (p PNCounter) Value() int64 { return int64(p.Up.Value()) - int64(p.Down.Value()) }

// Merge folds other into p.
func (p PNCounter) Merge(other PNCounter) {
	p.Up.Merge(other.Up)
	p.Down.Merge(other.Down)
}
