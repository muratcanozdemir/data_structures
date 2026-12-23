package pregel

import (
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/muratcanozdemir/data_structures/capstone/disk"
	"github.com/muratcanozdemir/data_structures/capstone/gobs"
	"github.com/muratcanozdemir/data_structures/capstone/record"
)

// Vertex is a node of the graph with its edges. Vertices are numbered from 0.
type Vertex[V any] struct {
	ID    int
	Value V
	Edges []Edge
}

// Edge leads to another vertex.
type Edge struct {
	To     int
	Weight float64
}

// Program is what a vertex does in a superstep.
type Program[V, M any] func(ctx *Context[M], v *Vertex[V], msgs []M)

// Config says how to run a program.
type Config[M any] struct {
	Workers int // 4 if zero

	// Combine, if set, makes one message of two for the same vertex, before
	// they are sent. The program must not care whether it was.
	Combine func(a, b M) M

	// Aggregators each make one number of all those that vertices give them
	// in a superstep. Every vertex can read it in the next.
	Aggregators map[string]func(a, b float64) float64

	MaxSupersteps   int     // give up after this many; 1000 if zero
	CheckpointEvery int     // supersteps between checkpoints; no checkpoints if zero
	Disk            disk.FS // where they go; in memory if nil
	Dir             string  // the directory for them; needed if Disk is set

	// Lose, if set, is asked before each superstep whether a worker dies now.
	Lose func(superstep int) (worker int, ok bool)
}

// Stats counts what a run cost.
type Stats struct {
	Supersteps  int // run, counting those run again
	Computed    int // vertices run
	Sent        int // messages sent by vertices
	Delivered   int // messages left after combining
	Remote      int // of those, from one worker to another
	Checkpoints int
	Recoveries  int
}

// Context is what a vertex can do besides change itself.
type Context[M any] struct {
	w         *worker[M]
	superstep int
	n         int
	v         int
	edges     []Edge
	halt      bool
}

// Superstep is the number of this superstep, from 0.
func (c *Context[M]) Superstep() int { return c.superstep }

// Vertices is how many vertices the graph has.
func (c *Context[M]) Vertices() int { return c.n }

// Send sends a message to arrive in the next superstep.
func (c *Context[M]) Send(to int, m M) {
	if to < 0 || to >= c.n {
		c.w.err = fmt.Errorf("pregel: vertex %d sent to %d, which is not there", c.v, to)
		return
	}
	c.w.send(to, m)
}

// SendToNeighbors sends the same message along every edge.
func (c *Context[M]) SendToNeighbors(m M) {
	for _, e := range c.edges {
		c.Send(e.To, m)
	}
}

// VoteToHalt puts the vertex to sleep until a message comes for it.
func (c *Context[M]) VoteToHalt() { c.halt = true }

// Aggregate gives a number to an aggregator.
func (c *Context[M]) Aggregate(name string, x float64) {
	f, ok := c.w.reduce[name]
	if !ok {
		c.w.err = fmt.Errorf("pregel: no aggregator %q", name)
		return
	}
	if old, had := c.w.totals[name]; had {
		x = f(old, x)
	}
	c.w.totals[name] = x
}

// Aggregated is what an aggregator made of the last superstep's numbers.
func (c *Context[M]) Aggregated(name string) (float64, bool) {
	x, ok := c.w.previous[name]
	return x, ok
}

type envelope[M any] struct {
	To int
	M  M
}

// worker holds its share of the vertices. Vertex v belongs to worker v mod the
// number of workers, at position v divided by it.
type worker[M any] struct {
	halted []bool
	inbox  [][]M

	out      [][]envelope[M] // by the worker it is for
	at       []map[int]int   // where in out a vertex's combined message is
	combine  func(a, b M) M
	reduce   map[string]func(a, b float64) float64
	previous map[string]float64
	totals   map[string]float64
	computed int
	sent     int
	err      error
}

// ANCHOR: send

// send puts a message by for the worker that has its vertex, combining it with
// one already waiting for the same vertex.
func (w *worker[M]) send(to int, m M) {
	w.sent++
	d := to % len(w.out)
	if w.combine != nil {
		if i, ok := w.at[d][to]; ok {
			w.out[d][i].M = w.combine(w.out[d][i].M, m)
			return
		}
		w.at[d][to] = len(w.out[d])
	}
	w.out[d] = append(w.out[d], envelope[M]{to, m})
}

// ANCHOR_END: send

type engine[V, M any] struct {
	cfg      Config[M]
	program  Program[V, M]
	vertices []Vertex[V]
	workers  []*worker[M]
	totals   map[string]float64 // of the last superstep
	stats    Stats
}

// Run runs a program on a graph until every vertex has halted and no message is
// left, and returns the vertices as they end up. The vertices and edges given
// are not changed; what a value points to is shared with them.
func Run[V, M any](vertices []Vertex[V], program Program[V, M], cfg Config[M]) ([]Vertex[V], Stats, error) {
	if cfg.Workers < 0 || cfg.MaxSupersteps < 0 || cfg.CheckpointEvery < 0 {
		return nil, Stats{}, errors.New("pregel: bad config")
	}
	if cfg.Workers == 0 {
		cfg.Workers = 4
	}
	if cfg.MaxSupersteps == 0 {
		cfg.MaxSupersteps = 1000
	}
	if cfg.Disk == nil {
		cfg.Disk, cfg.Dir = disk.NewMem(), "/checkpoints"
	}
	if cfg.CheckpointEvery > 0 && cfg.Dir == "" {
		return nil, Stats{}, errors.New("pregel: no directory for the checkpoints")
	}
	for i, v := range vertices {
		if v.ID != i {
			return nil, Stats{}, fmt.Errorf("pregel: vertex %d is in place %d", v.ID, i)
		}
	}
	e := &engine[V, M]{cfg: cfg, program: program, vertices: slices.Clone(vertices), totals: map[string]float64{}}
	for i := range e.vertices {
		e.vertices[i].Edges = slices.Clone(e.vertices[i].Edges)
	}
	for i := range cfg.Workers {
		n := (len(vertices) - i + cfg.Workers - 1) / cfg.Workers
		e.workers = append(e.workers, &worker[M]{halted: make([]bool, n), inbox: make([][]M, n), combine: cfg.Combine, reduce: cfg.Aggregators})
	}
	if cfg.CheckpointEvery > 0 {
		// A crash in the middle of a checkpoint leaves part of one behind.
		checkpoint := func(name string) bool { return strings.HasPrefix(name, "worker-") }
		if err := record.RemoveTemporariesIn(cfg.Disk, cfg.Dir, checkpoint); err != nil {
			return nil, Stats{}, err
		}
	}
	err := e.run()
	messages.Add(float64(e.stats.Sent))
	return e.vertices, e.stats, err
}

// ANCHOR: run

func (e *engine[V, M]) run() error {
	step, saved := 0, -1
	for e.stats.Supersteps < e.cfg.MaxSupersteps {
		if every := e.cfg.CheckpointEvery; every > 0 && step%every == 0 && step != saved {
			if err := e.checkpoint(step); err != nil {
				return err
			}
			saved = step
		}
		if e.cfg.Lose != nil {
			if w, ok := e.cfg.Lose(step); ok {
				if saved < 0 || w < 0 || w >= len(e.workers) {
					return fmt.Errorf("pregel: worker %d lost with no checkpoint to go back to", w)
				}
				// What the lost worker had is gone, and the others have moved
				// on from the checkpoint: all go back to it.
				if err := e.restore(saved); err != nil {
					return err
				}
				step = saved
				e.stats.Recoveries++
				recoveries.Inc()
			}
		}
		active, err := e.superstep(step)
		if err != nil {
			return err
		}
		step++
		if !active {
			return nil
		}
	}
	return fmt.Errorf("pregel: still running after %d supersteps", e.cfg.MaxSupersteps)
}

// superstep runs every vertex that is awake or has mail, then carries the
// messages across. It reports whether there is anything left to do.
func (e *engine[V, M]) superstep(step int) (bool, error) {
	var wg sync.WaitGroup
	for id, w := range e.workers {
		w.out = make([][]envelope[M], len(e.workers))
		w.at = make([]map[int]int, len(e.workers))
		for i := range w.at {
			w.at[i] = map[int]int{}
		}
		w.previous, w.totals, w.computed, w.sent = e.totals, map[string]float64{}, 0, 0
		wg.Go(func() {
			// A worker changes only its own vertices, so the workers need no
			// locks among them.
			for i := range w.halted {
				msgs := w.inbox[i]
				if w.halted[i] && len(msgs) == 0 {
					continue
				}
				v := id + i*len(e.workers)
				ctx := Context[M]{w: w, superstep: step, n: len(e.vertices), v: v, edges: e.vertices[v].Edges}
				e.program(&ctx, &e.vertices[v], msgs)
				w.halted[i], w.inbox[i] = ctx.halt, nil
				w.computed++
			}
		})
	}
	wg.Wait() // the barrier
	e.stats.Supersteps++
	supersteps.Inc()

	// Deliver in the order of the workers, so that a run can be repeated.
	totals := map[string]float64{}
	mail := false
	for from, w := range e.workers {
		if w.err != nil {
			return false, w.err
		}
		e.stats.Computed += w.computed
		e.stats.Sent += w.sent
		for to, batch := range w.out {
			e.stats.Delivered += len(batch)
			if to != from {
				e.stats.Remote += len(batch)
			}
			for _, env := range batch {
				box := &e.workers[to].inbox[env.To/len(e.workers)]
				if e.cfg.Combine != nil && len(*box) > 0 {
					(*box)[0] = e.cfg.Combine((*box)[0], env.M)
				} else {
					*box = append(*box, env.M)
				}
				mail = true
			}
		}
		for _, name := range slices.Sorted(maps.Keys(w.totals)) {
			x := w.totals[name]
			if old, had := totals[name]; had {
				x = e.cfg.Aggregators[name](old, x)
			}
			totals[name] = x
		}
	}
	e.totals = totals
	if mail {
		return true, nil
	}
	for _, w := range e.workers {
		if slices.Contains(w.halted, false) {
			return true, nil
		}
	}
	return false, nil
}

// ANCHOR_END: run

// saved is what one worker writes down at a checkpoint.
type saved[V, M any] struct {
	Step     int
	Vertices []Vertex[V]
	Halted   []bool
	Inbox    [][]M
	Totals   map[string]float64
}

func (e *engine[V, M]) path(worker int) string {
	return filepath.Join(e.cfg.Dir, fmt.Sprintf("worker-%d", worker))
}

// ANCHOR: checkpoint

// checkpoint writes down, for each worker, everything that the next superstep
// depends on: the vertices, which of them sleep, the messages that have arrived
// and what the aggregators made.
func (e *engine[V, M]) checkpoint(step int) error {
	if err := e.cfg.Disk.MkdirAll(e.cfg.Dir); err != nil {
		return err
	}
	for id, w := range e.workers {
		s := saved[V, M]{Step: step, Halted: w.halted, Inbox: w.inbox, Totals: e.totals}
		for i := range w.halted {
			s.Vertices = append(s.Vertices, e.vertices[id+i*len(e.workers)])
		}
		data, err := gobs.Encode(s)
		if err != nil {
			return err
		}
		if err := record.WriteSealedOn(e.cfg.Disk, e.path(id), data); err != nil {
			return err
		}
	}
	e.stats.Checkpoints++
	return nil
}

func (e *engine[V, M]) restore(step int) error {
	for id, w := range e.workers {
		data, err := record.ReadSealedOn(e.cfg.Disk, e.path(id))
		if err != nil {
			return err
		}
		var s saved[V, M]
		if err := gobs.Decode(data, &s); err != nil {
			return err
		}
		if s.Step != step || len(s.Vertices) != len(w.halted) {
			return fmt.Errorf("pregel: the checkpoint of worker %d is not of superstep %d", id, step)
		}
		// gob leaves out what is empty, so the slices are made again.
		copy(w.halted, s.Halted)
		clear(w.inbox)
		copy(w.inbox, s.Inbox)
		e.totals = s.Totals
		for _, v := range s.Vertices {
			e.vertices[v.ID] = v
		}
	}
	return nil
}

// ANCHOR_END: checkpoint
