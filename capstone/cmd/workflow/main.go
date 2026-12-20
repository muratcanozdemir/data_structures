// Command workflow runs the tasks in a workflow file, skipping unchanged ones.
//
// The file's commands run with your permissions: only run files you trust.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/telemetry"
	"github.com/muratcanozdemir/data_structures/capstone/workflow"
)

func main() {
	defer telemetry.Report()
	path := flag.String("f", "workflow.json", "workflow file")
	jobs := flag.Int("j", runtime.NumCPU(), "tasks to run at once")
	failFast := flag.Bool("fail-fast", false, "stop the rest of a pipeline when one of its tasks fails")
	flag.Parse()
	if err := run(*path, flag.Args(), *jobs, *failFast); err != nil {
		fmt.Fprintln(os.Stderr, "workflow:", err)
		os.Exit(1)
	}
}

func run(path string, targets []string, jobs int, failFast bool) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var file struct {
		Tasks []workflow.Task `json:"tasks"`
	}
	if err := json.Unmarshal(data, &file); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	failed := 0
	dir := filepath.Dir(path)
	_, err = workflow.Run(ctx, file.Tasks, targets, workflow.Options{
		Dir: dir, Cache: filepath.Join(dir, ".workflow"), Workers: jobs, FailFast: failFast,
		Report: func(r workflow.Result) {
			line := fmt.Sprintf("%-7s %s", r.Status, r.Task)
			if r.Status == workflow.Ran {
				line += fmt.Sprintf("  (%v)", r.Duration.Round(time.Millisecond))
			}
			if r.Reason != "" {
				line += "  " + r.Reason
			}
			fmt.Println(line)
			if r.Status == workflow.Failed || r.Status == workflow.UndoFailed {
				failed++
				if r.Output != "" {
					fmt.Println("  " + strings.ReplaceAll(strings.TrimSpace(r.Output), "\n", "\n  "))
				}
			}
		},
	})
	if err == nil && ctx.Err() != nil {
		err = fmt.Errorf("interrupted")
	}
	if err == nil && failed > 0 {
		err = fmt.Errorf("%d task(s) failed", failed)
	}
	return err
}
