// Package workflow runs a graph of tasks, in parallel where it can, and skips
// those whose command and inputs are unchanged since an earlier success. When a
// pipeline fails, it undoes the steps that say how.
//
// A workflow file is a program: its commands run with your permissions, with no
// sandbox. A file a task reads but does not declare is invisible to the cache.
package workflow

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/backoff"
	"github.com/muratcanozdemir/data_structures/capstone/heap"
	"github.com/muratcanozdemir/data_structures/capstone/telemetry"
)

// Statuses a task can end with.
const (
	Ran     = "ran"
	Cached  = "cached"
	Failed  = "failed"
	Skipped = "skipped" // something it needs failed, or the run was stopped

	Undone     = "undone"      // its pipeline failed and its Undo command ran
	UndoFailed = "undo failed" // its Undo command failed, and will be tried again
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
// in the order the tasks finished, with one more for each step undone. The
// error reports a bad workflow or a journal that cannot be read or written;
// failed tasks show up only in the results.
func Run(ctx context.Context, tasks []Task, targets []string, options Options) (_ []Result, err error) {
	ctx, end := runs.Trace(ctx)
	defer end(&err)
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

	release, err := holdCache(options.Cache)
	if err != nil {
		return nil, err
	}
	defer release()

	steps, err := openJournal(options.Cache)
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
	members := map[int][]string{}           // the tasks of each component
	remaining := map[int]int{}              // and how many have not ended
	spoiled := map[int]bool{}               // and whether any did not succeed
	for i, t := range g.tasks {
		c := g.component[i]
		members[c] = append(members[c], t.Name)
		remaining[c]++
	}
	for i, deps := range g.deps {
		waiting[i] = len(deps)
		if len(deps) == 0 {
			ready.Push(i)
		}
	}

	var results []Result
	done := make(chan finished)
	running, ended := 0, 0
	report := func(r Result) {
		results = append(results, r)
		if options.Report != nil {
			options.Report(r)
		}
	}
	var journalErr error
	// Sagas that an earlier run gave up on are undone before anything is run.
	stuck, err := steps.undo(ctx, store, options, map[string]bool{}, report)
	if err != nil {
		return results, err
	}
	held := map[int]string{} // components that must wait for an undo
	for _, p := range steps.steps {
		if i := slices.IndexFunc(g.tasks, func(t Task) bool { return t.Name == p.Task }); i >= 0 && p.Undoing {
			held[g.component[i]] = p.Task + " not undone"
		}
	}
	finish := func(f finished) {
		report(f.result)
		ended++
		actions[f.task] = f.action
		bad := f.result.Status == Failed || f.result.Status == Skipped
		if f.result.Status == Failed {
			broken[g.component[f.task]] = true
		}
		c := g.component[f.task]
		if bad {
			spoiled[c] = true
		}
		// A task that failed because the run was stopped has not failed its
		// saga: the next run carries on with it.
		if f.result.Status == Failed && ctx.Err() == nil {
			journalErr = errors.Join(journalErr, steps.fail(members[c]))
		}
		if remaining[c]--; remaining[c] == 0 && !spoiled[c] {
			journalErr = errors.Join(journalErr, steps.forget(members[c]...))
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
	for ended < len(g.tasks) {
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
			case held[g.component[i]] != "":
				reason = held[g.component[i]]
			case options.FailFast && broken[g.component[i]]:
				reason = "fail fast"
			case g.tasks[i].Undo != "" && broken[g.component[i]]:
				reason = "pipeline failed" // it would only be undone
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
			t := g.tasks[i]
			step := pending{Task: t.Name, Undo: t.Undo, Needs: g.needs(i), Retries: t.Retries}
			go func() {
				result, a := execute(ctx, store, steps, step, options, t, deps, names)
				done <- finished{i, result, a}
			}()
		}
		if running > 0 {
			f := <-done
			running--
			finish(f)
		}
	}
	// Steps of a pipeline that failed may have started after it did.
	for c := range broken {
		if ctx.Err() == nil {
			journalErr = errors.Join(journalErr, steps.fail(members[c]))
		}
	}
	_, err = steps.undo(ctx, store, options, stuck, report)
	return results, errors.Join(journalErr, err)
}

// execute brings one task up to date.
// execute is run, counted and traced.
func execute(ctx context.Context, store cache, steps *journal, step pending, options Options, t Task, deps []action, names []string) (Result, action) {
	start := time.Now()
	ctx, span := telemetry.Child(ctx, "task "+t.Name)
	result, a := run(ctx, store, steps, step, options, t, deps, names)
	tasks.Inc(fmt.Sprint(result.Status))
	ran.Since(start)
	span.Set("status", fmt.Sprint(result.Status))
	span.End(nil)
	return result, a
}

func run(ctx context.Context, store cache, steps *journal, step pending, options Options, t Task, deps []action, names []string) (Result, action) {
	dir := options.Dir
	result := Result{Task: t.Name, Status: Failed}
	files, err := inputs(dir, t, deps, names)
	if err != nil {
		result.Reason = err.Error()
		return result, action{}
	}
	id := key(t, files)
	var a action
	var found bool
	if t.Undo == "" {
		found = store.load("actions", id, &a)
	} else {
		var e effect
		found = store.load("effects", digest([]byte(t.Name)), &e) && e.Key == id
		a = e.Action
	}
	if found && store.restore(dir, a) {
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

	if t.Undo != "" {
		// On disk before the command runs: first how to undo it, then that no
		// earlier result holds any more.
		err = steps.add(step)
		if err == nil {
			err = store.store("effects", digest([]byte(t.Name)), effect{})
		}
		if err != nil {
			result.Reason = err.Error()
			return result, action{}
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
		if t.Undo == "" {
			err = store.store("actions", id, a)
		} else {
			err = store.store("effects", digest([]byte(t.Name)), effect{id, a})
		}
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
