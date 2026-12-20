package workflow

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/muratcanozdemir/data_structures/capstone/unionfind"
)

// Task is one step. Inputs are glob patterns and Outputs are files, both
// relative to the workflow's directory.
type Task struct {
	Name    string   `json:"name"`
	Run     string   `json:"run"` // a shell command
	Deps    []string `json:"deps,omitempty"`
	Inputs  []string `json:"inputs,omitempty"`
	Outputs []string `json:"outputs,omitempty"`
	Retries int      `json:"retries,omitempty"`
	// Undo is a shell command that takes back what Run changed outside the
	// workflow. It must be safe when Run did nothing or only part of its work,
	// and safe to run again.
	Undo string `json:"undo,omitempty"`
}

// ErrCycle is returned for dependencies that go in a circle.
var ErrCycle = errors.New("dependency cycle")

type graph struct {
	tasks      []Task
	deps       [][]int
	dependents [][]int
	order      []int // topological
	component  []int // tasks with no path between them differ
}

// newGraph checks the tasks and keeps only those needed for the targets, or all
// of them if there are no targets.
func newGraph(tasks []Task, targets []string) (*graph, error) {
	byName := map[string]Task{}
	producer := map[string]string{}
	for _, t := range tasks {
		if _, twice := byName[t.Name]; twice || t.Name == "" || t.Run == "" || strings.ContainsAny(t.Name, `/\`) {
			return nil, fmt.Errorf("task %q: need a unique name without slashes, and a command", t.Name)
		}
		byName[t.Name] = t
		for _, path := range append(slices.Clone(t.Inputs), t.Outputs...) {
			if !filepath.IsLocal(path) {
				return nil, fmt.Errorf("task %q: %q leaves the workflow directory", t.Name, path)
			}
		}
		for _, path := range t.Outputs {
			clean := filepath.Clean(path)
			if other, taken := producer[clean]; taken {
				return nil, fmt.Errorf("%q is an output of both %q and %q", path, other, t.Name)
			}
			producer[clean] = t.Name
		}
	}

	// Depth-first from the targets gives a topological order and finds cycles.
	g := &graph{}
	index := map[string]int{}
	visiting := map[string]bool{}
	var visit func(name string) error
	visit = func(name string) error {
		if _, done := index[name]; done {
			return nil
		}
		t, ok := byName[name]
		if !ok {
			return fmt.Errorf("unknown task %q", name)
		}
		if visiting[name] {
			return fmt.Errorf("%w through %q", ErrCycle, name)
		}
		visiting[name] = true
		var deps []int
		for _, dep := range t.Deps {
			if err := visit(dep); err != nil {
				return err
			}
			deps = append(deps, index[dep])
		}
		index[name] = len(g.tasks)
		g.order = append(g.order, len(g.tasks))
		g.tasks, g.deps, g.dependents = append(g.tasks, t), append(g.deps, deps), append(g.dependents, nil)
		return nil
	}
	if len(targets) == 0 {
		for _, t := range tasks {
			targets = append(targets, t.Name)
		}
	}
	for _, name := range targets {
		if err := visit(name); err != nil {
			return nil, err
		}
	}

	sets := unionfind.New(len(g.tasks))
	for i, deps := range g.deps {
		for _, d := range deps {
			g.dependents[d] = append(g.dependents[d], i)
			sets.Union(i, d)
		}
	}
	for i := range g.tasks {
		g.component = append(g.component, sets.Find(i))
	}
	return g, nil
}

// needs names every task that task i depends on, directly or not.
func (g *graph) needs(i int) []string {
	var names []string
	seen := map[int]bool{}
	var walk func(int)
	walk = func(i int) {
		for _, d := range g.deps[i] {
			if !seen[d] {
				seen[d] = true
				names = append(names, g.tasks[d].Name)
				walk(d)
			}
		}
	}
	walk(i)
	return names
}

// priorities is, for each task, the expected time from its start to the end of
// the longest chain behind it. Starting those first shortens the whole run.
func (g *graph) priorities(cost func(name string) float64) []float64 {
	out := make([]float64, len(g.tasks))
	for _, i := range slices.Backward(g.order) {
		for _, d := range g.dependents[i] {
			out[i] = max(out[i], out[d])
		}
		out[i] += cost(g.tasks[i].Name)
	}
	return out
}
