// Package workflow runs a graph of tasks, in parallel where it can, and skips
// those whose command and inputs are unchanged since an earlier success.
//
// A workflow file is a program: its commands run with your permissions, with no
// sandbox. A file a task reads but does not declare is invisible to the cache.
package workflow

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/backoff"
	"github.com/muratcanozdemir/data_structures/capstone/heap"
)

// Statuses a task can end with.
const (
	Ran     = "ran"
	Cached  = "cached"
	Failed  = "failed"
	Skipped = "skipped" // something it needs failed, or the run was stopped
)

// Result describes what happened to one task.
type Result struct {
	Task     string
	Status   string
	Reason   string // why it ran, or why it did not
	Output   string // combined stdout and stderr
	Attempts int
	Duration time.Duration
}

// Options configure a run. Zero values select one worker and no fail-fast.
type Options struct {
	Dir     string // where commands run and paths are relative to
	Cache   string // where results are kept
	Workers int
	// FailFast stops starting tasks that are connected to a failed one.
	// Unrelated pipelines carry on either way.
	FailFast bool
	Report   func(Result) // called as each task ends, one at a time
	// Backoff is about how long a failed task waits before its first retry,
	// and MaxBackoff the longest it waits before a later one.
	Backoff, MaxBackoff time.Duration
}

type finished struct {
	task   int
	result Result
	action action
}

// Run executes the tasks needed for the targets (all, if none). The results are
// in the order the tasks finished. The error reports a bad workflow; failed
// tasks show up only in the results.
func Run(ctx context.Context, tasks []Task, targets []string, options Options) ([]Result, error) {
	if options.Backoff <= 0 {
		options.Backoff = 100 * time.Millisecond
	}
	if options.MaxBackoff <= 0 {
		options.MaxBackoff = 10 * time.Second
	}
	g, err := newGraph(tasks, targets)
	if err != nil {
		return nil, err
	}
	store, err := newCache(options.Cache)
	if err != nil {
		return nil, err
	}

	priority := g.priorities(func(name string) float64 {
		var l last
		if store.load("last", name, &l) {
			return max(l.Duration.Seconds(), 0.001)
		}
		return 1 // never run: count it as a link in the chain
	})
	ready := heap.New(func(a, b int) bool {
		return priority[a] > priority[b] || (priority[a] == priority[b] && a < b)
	})

	waiting := make([]int, len(g.tasks))
	actions := make([]action, len(g.tasks))
	blocked := make([]string, len(g.tasks)) // why a task must not run
	broken := map[int]bool{}                // components with a failure
	for i, deps := range g.deps {
		waiting[i] = len(deps)
		if len(deps) == 0 {
			ready.Push(i)
		}
	}

	var results []Result
	done := make(chan finished)
	running := 0
	finish := func(f finished) {
		results = append(results, f.result)
		if options.Report != nil {
			options.Report(f.result)
		}
		actions[f.task] = f.action
		bad := f.result.Status == Failed || f.result.Status == Skipped
		if f.result.Status == Failed {
			broken[g.component[f.task]] = true
		}
		for _, d := range g.dependents[f.task] {
			if bad {
				blocked[d] = g.tasks[f.task].Name + " " + f.result.Status
			}
			if waiting[d]--; waiting[d] == 0 {
				ready.Push(d)
			}
		}
	}
	for len(results) < len(g.tasks) {
		for running < max(options.Workers, 1) {
			i, ok := ready.Pop()
			if !ok {
				break
			}
			reason := blocked[i]
			switch {
			case reason != "":
			case ctx.Err() != nil:
				reason = "stopped"
			case options.FailFast && broken[g.component[i]]:
				reason = "fail fast"
			}
			if reason != "" {
				finish(finished{task: i, result: Result{Task: g.tasks[i].Name, Status: Skipped, Reason: reason}})
				continue
			}
			var deps []action
			var names []string
			for _, d := range g.deps[i] {
				deps, names = append(deps, actions[d]), append(names, g.tasks[d].Name)
			}
			running++
			go func() {
				result, a := execute(ctx, store, options, g.tasks[i], deps, names)
				done <- finished{i, result, a}
			}()
		}
		if running > 0 {
			f := <-done
			running--
			finish(f)
		}
	}
	return results, nil
}

// execute brings one task up to date.
func execute(ctx context.Context, store cache, options Options, t Task, deps []action, names []string) (Result, action) {
	dir := options.Dir
	result := Result{Task: t.Name, Status: Failed}
	files, err := inputs(dir, t, deps, names)
	if err != nil {
		result.Reason = err.Error()
		return result, action{}
	}
	id := key(t, files)
	var a action
	if store.load("actions", id, &a) && store.restore(dir, a) {
		result.Status = Cached
		return result, a
	}

	var previous last
	switch {
	case !store.load("last", t.Name, &previous):
		result.Reason = "no earlier success"
	case previous.Run != t.Run:
		result.Reason = "command changed"
	default:
		if changed := changes(previous.Files, files); len(changed) > 0 {
			result.Reason = "changed: " + strings.Join(changed, ", ")
		} else {
			result.Reason = "result not in cache"
		}
	}

	start := time.Now()
	var output bytes.Buffer
	for result.Attempts <= t.Retries && ctx.Err() == nil {
		// A worker stays taken while its task waits to be tried again.
		if result.Attempts > 0 && backoff.Sleep(ctx,
			backoff.Delay(result.Attempts, options.Backoff, options.MaxBackoff)) != nil {
			break
		}
		result.Attempts++
		err = shell(ctx, dir, t.Run, &output)
		if err == nil {
			a, err = store.save(dir, t.Outputs)
		}
		if err == nil {
			break
		}
		fmt.Fprintf(&output, "attempt %d: %v\n", result.Attempts, err)
	}
	result.Duration, result.Output = time.Since(start), output.String()
	if err == nil && result.Attempts > 0 {
		err = store.store("actions", id, a)
		if err == nil {
			err = store.store("last", t.Name, last{t.Run, files, result.Duration})
		}
	}
	if err != nil || result.Attempts == 0 {
		return result, action{}
	}
	result.Status = Ran
	return result, a
}

// shell runs a command, killing its whole process group if ctx ends.
func shell(ctx context.Context, dir, command string, output io.Writer) error {
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", command)
	cmd.Dir, cmd.Stdout, cmd.Stderr = dir, output, output
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = time.Second
	return cmd.Run()
}
