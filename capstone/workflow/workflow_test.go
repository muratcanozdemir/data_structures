package workflow

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

type project struct {
	t     *testing.T
	dir   string
	tasks []Task
}

func (p project) write(name, content string) {
	if err := os.WriteFile(filepath.Join(p.dir, name), []byte(content), 0o644); err != nil {
		p.t.Fatal(err)
	}
}

// run returns "name=status" for each task, sorted.
func (p project) run(options Options, targets ...string) (string, map[string]Result) {
	p.t.Helper()
	options.Dir, options.Cache = p.dir, filepath.Join(p.dir, ".cache")
	results, err := Run(context.Background(), p.tasks, targets, options)
	if err != nil {
		p.t.Fatal(err)
	}
	var summary []string
	byName := map[string]Result{}
	for _, r := range results {
		summary, byName[r.Task] = append(summary, r.Task+"="+r.Status), r
	}
	slices.Sort(summary)
	return strings.Join(summary, " "), byName
}

func (p project) want(status string) map[string]Result {
	p.t.Helper()
	got, results := p.run(Options{Workers: 4})
	if got != status {
		p.t.Fatalf("got  %s\nwant %s\n%+v", got, status, results)
	}
	return results
}

func TestRunsOnlyWhatChanged(t *testing.T) {
	p := project{t: t, dir: t.TempDir(), tasks: []Task{
		{Name: "strip", Run: "grep -v '^#' src.txt > code.txt", Inputs: []string{"src.txt"}, Outputs: []string{"code.txt"}},
		{Name: "count", Run: "wc -l < code.txt > count.txt", Deps: []string{"strip"}, Outputs: []string{"count.txt"}},
		{Name: "other", Run: "cp *.md all", Inputs: []string{"*.md"}, Outputs: []string{"all"}},
	}}
	p.write("src.txt", "# one\na\nb\n")
	p.write("x.md", "x")
	p.want("count=ran other=ran strip=ran")
	p.want("count=cached other=cached strip=cached")

	// A comment changes the input of strip but not its output.
	p.write("src.txt", "# two\na\nb\n")
	r := p.want("count=cached other=cached strip=ran")
	if r["strip"].Reason != "changed: src.txt" {
		t.Fatal(r["strip"].Reason)
	}
	p.write("src.txt", "a\nb\nc\n")
	r = p.want("count=ran other=cached strip=ran")
	if r["count"].Reason != "changed: strip:code.txt" {
		t.Fatal(r["count"].Reason)
	}
	// Deleted outputs come back from the cache, and old inputs hit again.
	os.Remove(filepath.Join(p.dir, "count.txt"))
	p.write("src.txt", "# one\na\nb\n")
	p.want("count=cached other=cached strip=cached")
	if got, _ := os.ReadFile(filepath.Join(p.dir, "count.txt")); strings.TrimSpace(string(got)) != "2" {
		t.Fatalf("restored %q", got)
	}
}

func TestFailuresRetriesAndResume(t *testing.T) {
	p := project{t: t, dir: t.TempDir(), tasks: []Task{
		{Name: "flaky", Run: "test -f seen || { touch seen; exit 1; }", Retries: 1},
		{Name: "base", Run: "true"},
		{Name: "broken", Run: "test -f fixed", Deps: []string{"base"}},
		{Name: "after", Run: "true", Deps: []string{"broken"}},
		{Name: "slow", Run: "sleep 0.3", Deps: []string{"base"}},
		{Name: "sibling", Run: "true", Deps: []string{"slow"}},
	}}
	r := p.want("after=skipped base=ran broken=failed flaky=ran sibling=ran slow=ran")
	if r["flaky"].Attempts != 2 || r["after"].Reason != "broken failed" {
		t.Fatalf("%+v", r)
	}
	// Fail fast stops the rest of the failed pipeline, and only that one.
	p.tasks[4].Run = "sleep 0.31"
	if got, _ := p.run(Options{Workers: 4, FailFast: true}); got !=
		"after=skipped base=cached broken=failed flaky=cached sibling=skipped slow=ran" {
		t.Fatal(got)
	}
	// After the fix, only what had not succeeded runs.
	p.write("fixed", "")
	p.want("after=ran base=cached broken=ran flaky=cached sibling=cached slow=cached")
}

func TestParallelAndCriticalPathFirst(t *testing.T) {
	// Each waits for the other's file, so they only finish if run together.
	meet := "touch %s; for i in $(seq 100); do test -f %s && exit 0; sleep 0.05; done; exit 1"
	p := project{t: t, dir: t.TempDir(), tasks: []Task{
		{Name: "a", Run: fmt.Sprintf(meet, "a", "b")},
		{Name: "b", Run: fmt.Sprintf(meet, "b", "a")},
	}}
	p.want("a=ran b=ran")

	var order []string
	p.tasks = []Task{{Name: "leaf", Run: "true"}, {Name: "root", Run: "true "},
		{Name: "mid", Run: "true", Deps: []string{"root"}}, {Name: "end", Run: "true", Deps: []string{"mid"}}}
	p.run(Options{Workers: 1, Report: func(r Result) { order = append(order, r.Task) }})
	if order[0] != "root" || order[1] != "mid" {
		t.Fatal("longest chain not started first:", order)
	}
}

func TestBadWorkflowsAndCancel(t *testing.T) {
	for _, bad := range [][]Task{
		{{Name: "a", Run: "x", Deps: []string{"b"}}, {Name: "b", Run: "x", Deps: []string{"a"}}},
		{{Name: "a", Run: "x", Deps: []string{"missing"}}},
		{{Name: "a", Run: "x", Outputs: []string{"../out"}}},
		{{Name: "a", Run: "x", Outputs: []string{"o"}}, {Name: "b", Run: "x", Outputs: []string{"./o"}}},
		{{Name: "../a", Run: "x"}},
	} {
		if _, err := Run(context.Background(), bad, nil, Options{Cache: t.TempDir()}); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
	if _, err := newGraph([]Task{{Name: "a", Run: "x", Deps: []string{"a"}}}, nil); !errors.Is(err, ErrCycle) {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	results, err := Run(ctx, []Task{{Name: "a", Run: "sleep 30 & wait"}, {Name: "b", Run: "true", Deps: []string{"a"}}},
		nil, Options{Dir: t.TempDir(), Cache: t.TempDir()})
	if err != nil || time.Since(start) > 10*time.Second || results[0].Status != Failed || results[1].Status != Skipped {
		t.Fatal(results, err)
	}
}

// Many tasks producing identical content store the same object at once.
func TestIdenticalOutputsAtOnce(t *testing.T) {
	for round := range 20 {
		var tasks []Task
		for i := range 16 {
			out := fmt.Sprintf("o%d", i)
			tasks = append(tasks, Task{Name: out, Run: "head -c 2000000 /dev/zero > " + out, Outputs: []string{out}})
		}
		dir := t.TempDir()
		results, err := Run(context.Background(), tasks, nil, Options{Dir: dir, Cache: dir + "/.c", Workers: 16})
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range results {
			if r.Status != Ran {
				t.Fatalf("round %d: %s %s: %s", round, r.Task, r.Status, r.Output)
			}
		}
	}
}

func TestRestoresReadOnlyOutput(t *testing.T) {
	dir := t.TempDir()
	tasks := []Task{{Name: "a", Run: "cp -f in out && chmod 444 out", Inputs: []string{"in"}, Outputs: []string{"out"}}}
	status := func(content string) string {
		os.WriteFile(filepath.Join(dir, "in"), []byte(content), 0o644)
		r, err := Run(context.Background(), tasks, nil, Options{Dir: dir, Cache: dir + "/.c"})
		if err != nil {
			t.Fatal(err)
		}
		return r[0].Status
	}
	status("one")
	status("two")
	if got := status("one"); got != Cached {
		t.Fatalf("earlier result not restored: %s", got)
	}
}

func TestRetriesWaitLonger(t *testing.T) {
	const base = 40 * time.Millisecond
	tasks := []Task{{Name: "broken", Run: "exit 1", Retries: 3}}
	options := Options{Dir: t.TempDir(), Cache: t.TempDir(), Backoff: base}
	start := time.Now()
	results, err := Run(context.Background(), tasks, nil, options)
	if err != nil || results[0].Status != Failed || results[0].Attempts != 4 {
		t.Fatal(results, err)
	}
	// At least half of 1, 2 and 4 times the base.
	if took := time.Since(start); took < 7*base/2 {
		t.Fatalf("four attempts in %v", took)
	}

	// Stopping the run ends the wait.
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	options.Backoff, options.MaxBackoff = time.Hour, time.Hour
	start = time.Now()
	results, err = Run(ctx, tasks, nil, options)
	if err != nil || results[0].Status != Failed || results[0].Attempts != 1 || time.Since(start) > time.Minute {
		t.Fatal(results, err)
	}
}
