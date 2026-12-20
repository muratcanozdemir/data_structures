package workflow

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func (p project) read(name string) string {
	data, _ := os.ReadFile(filepath.Join(p.dir, name))
	return strings.Join(strings.Fields(string(data)), " ")
}

// step appends to "log" when it runs and when it is undone.
func step(name string, deps ...string) Task {
	return Task{Name: name, Deps: deps,
		Run:  "echo +" + name + " >> log; test ! -f fail-" + name,
		Undo: "test ! -f stuck-" + name + " && echo -" + name + " >> log"}
}

func TestFailureUndoesThePipeline(t *testing.T) {
	p := project{t: t, dir: t.TempDir(), tasks: []Task{
		step("a"), step("b", "a"), step("c", "b"), step("other"),
	}}
	p.write("fail-c", "")
	got, _ := p.run(Options{})
	if got != "a=ran a=undone b=ran b=undone c=failed c=undone other=ran" {
		t.Fatal(got)
	}
	// The failed step may have done part of its work, so it is undone too.
	if log := p.read("log"); !strings.HasSuffix(log, "-c -b -a") || strings.Contains(log, "-other") {
		t.Fatal(log)
	}
	// What was undone runs again.
	os.Remove(filepath.Join(p.dir, "fail-c"))
	p.want("a=ran b=ran c=ran other=cached")
	p.want("a=cached b=cached c=cached other=cached")

	// A pipeline that succeeded is finished: a later failure leaves it alone.
	p.tasks = append(p.tasks, step("d", "c"))
	p.write("fail-d", "")
	if got, _ := p.run(Options{}); got != "a=cached b=cached c=cached d=failed d=undone other=cached" {
		t.Fatal(got)
	}
}

func TestOnlyTheLastEffectIsCached(t *testing.T) {
	p := project{t: t, dir: t.TempDir(), tasks: []Task{
		{Name: "set", Run: "cp version live", Undo: "true", Inputs: []string{"version"}},
	}}
	for _, version := range []string{"1", "2", "1"} {
		p.write("version", version)
		p.want("set=ran")
		if got := p.read("live"); got != version {
			t.Fatalf("live is %q, want %q", got, version)
		}
		p.want("set=cached")
	}
}

func TestStoppingIsNotFailure(t *testing.T) {
	p := project{t: t, dir: t.TempDir(), tasks: []Task{step("a"), step("b", "a")}}
	p.tasks[1].Run = "test -f go || sleep 30; test ! -f fail-b"
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	results, err := Run(ctx, p.tasks, nil, Options{Dir: p.dir, Cache: filepath.Join(p.dir, ".cache")})
	if err != nil || len(results) != 2 || p.read("log") != "+a" {
		t.Fatal(results, err, p.read("log"))
	}
	// The next run carries on, and if it fails, the earlier step is undone.
	p.write("go", "")
	p.write("fail-b", "")
	if got, _ := p.run(Options{}); got != "a=cached a=undone b=failed b=undone" {
		t.Fatal(got)
	}
}

func TestStuckUndoHoldsWhatItStandsOn(t *testing.T) {
	// b does not say how to be undone, so what c needs goes through it.
	b := step("b", "a")
	b.Undo = ""
	p := project{t: t, dir: t.TempDir(), tasks: []Task{step("a"), b, step("c", "b"), step("d", "c"), step("other")}}
	p.tasks[2].Retries = 1
	p.write("fail-d", "")
	p.write("stuck-c", "")
	got, results := p.run(Options{Backoff: time.Millisecond})
	if got != "a=ran b=ran c=ran c=undo failed d=failed d=undone other=ran" || results["c"].Attempts != 2 {
		t.Fatal(got, results["c"])
	}
	// Nothing is built on a half-undone pipeline.
	os.Remove(filepath.Join(p.dir, "fail-d"))
	if got, _ := p.run(Options{Backoff: time.Millisecond}); got != "a=skipped b=skipped c=skipped c=undo failed d=skipped other=cached" {
		t.Fatal(got)
	}
	// The journal has the command, so dropping the task does not lose it.
	os.Remove(filepath.Join(p.dir, "stuck-c"))
	all := p.tasks
	p.tasks = []Task{all[4]}
	if got, _ := p.run(Options{}); got != "a=undone c=undone other=cached" {
		t.Fatal(got)
	}
	p.tasks = all
	p.want("a=ran b=cached c=ran d=ran other=cached")
}

func TestDamagedJournalStopsTheRun(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "journal"), []byte("junk"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Run(context.Background(), []Task{step("a")}, nil, Options{Dir: dir, Cache: dir}); err == nil {
		t.Fatal("ran without knowing what is to be undone")
	}
}

// TestKilledRuns kills a whole process in the middle of each command, going
// forward and going back, and checks that later runs leave nothing half done.
func TestKilledRuns(t *testing.T) {
	if dir := os.Getenv("WORKFLOW_KILL_DIR"); dir != "" {
		var tasks []Task
		data, err := os.ReadFile(filepath.Join(dir, "tasks"))
		if err == nil {
			err = json.Unmarshal(data, &tasks)
		}
		if err == nil {
			_, err = Run(context.Background(), tasks, nil, Options{Dir: dir, Cache: filepath.Join(dir, ".cache")})
		}
		if err != nil {
			t.Fatal(err)
		}
		return
	}
	// Each command leaves a mark and, the first time, kills the process if told to.
	die := func(at string) string {
		return "; if test -f die-" + at + "; then rm die-" + at + "; kill -9 $PPID; sleep 5; fi"
	}
	var tasks []Task
	for i, name := range []string{"a", "b", "c"} {
		task := Task{Name: name,
			Run:  "touch did-" + name + die("run-"+name) + "; test " + name + " != c",
			Undo: "rm -f did-" + name + die("undo-"+name)}
		if i > 0 {
			task.Deps = []string{tasks[i-1].Name}
		}
		tasks = append(tasks, task)
	}
	data, err := json.Marshal(tasks)
	if err != nil {
		t.Fatal(err)
	}
	for _, at := range []string{"run-a", "run-b", "run-c", "undo-c", "undo-b", "undo-a"} {
		p := project{t: t, dir: t.TempDir()}
		p.write("tasks", string(data))
		p.write("die-"+at, "")
		child := func() error {
			cmd := exec.Command(os.Args[0], "-test.run=^TestKilledRuns$")
			cmd.Env = append(os.Environ(), "WORKFLOW_KILL_DIR="+p.dir)
			return cmd.Run()
		}
		if err := child(); err == nil {
			t.Fatalf("%s: not killed", at)
		}
		if err := child(); err != nil {
			t.Fatalf("%s: %v", at, err)
		}
		if left, _ := filepath.Glob(filepath.Join(p.dir, "did-*")); len(left) > 0 {
			t.Fatalf("%s: left %v", at, left)
		}
	}
}

func TestDeployExample(t *testing.T) {
	data, err := os.ReadFile("../deploy/workflow.json")
	if err != nil {
		t.Fatal(err)
	}
	var file struct{ Tasks []Task }
	if err := json.Unmarshal(data, &file); err != nil {
		t.Fatal(err)
	}
	p := project{t: t, dir: t.TempDir(), tasks: file.Tasks}
	deploy := func(version, live string) {
		p.write("version.txt", version)
		p.run(Options{})
		if got := p.read("site/live"); got != live {
			t.Fatalf("deploying %s: live is %q, want %q", version, got, live)
		}
	}
	deploy("broken", "")
	deploy("v1", "v1")
	deploy("v2", "v2")
	deploy("v3 broken", "v2")
	deploy("v1", "v1")
}
