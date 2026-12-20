package workflow

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/backoff"
	"github.com/muratcanozdemir/data_structures/capstone/disk"
	"github.com/muratcanozdemir/data_structures/capstone/record"
)

// A task with an Undo command is a step of a saga. The saga is its pipeline,
// the tasks connected to it, and lasts until all of them have succeeded,
// however many runs that takes. If one fails first, the steps taken are undone.

// pending is a step that has started in a saga that has not finished. It holds
// all that undoing needs, so that editing the workflow file does not lose it.
type pending struct {
	Task    string   `json:"task"`
	Undo    string   `json:"undo"`
	Needs   []string `json:"needs,omitempty"` // every task it depends on
	Retries int      `json:"retries,omitempty"`
	Undoing bool     `json:"undoing,omitempty"` // the saga failed: no going forward
}

// journal lists the pending steps in the order they first started, which puts
// each after what it needs. It is on disk before a step runs.
type journal struct {
	path  string
	mu    sync.Mutex
	steps []pending
}

func openJournal(dir string) (*journal, error) {
	j := &journal{path: filepath.Join(dir, "journal")}
	data, err := record.ReadSealedOn(disk.OS, j.path)
	if errors.Is(err, fs.ErrNotExist) {
		return j, nil
	}
	if err == nil {
		err = json.Unmarshal(data, &j.steps)
	}
	if err != nil {
		return nil, fmt.Errorf("journal of steps to undo: %w", err)
	}
	return j, nil
}

// write saves the journal. The caller holds the lock.
func (j *journal) write() error {
	data, err := json.Marshal(j.steps)
	if err != nil {
		return err
	}
	return record.WriteSealedOn(disk.OS, j.path, data)
}

func (j *journal) index(task string) int {
	return slices.IndexFunc(j.steps, func(p pending) bool { return p.Task == task })
}

// add records that a step is about to run.
func (j *journal) add(step pending) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if i := j.index(step.Task); i >= 0 {
		j.steps[i] = step
	} else {
		j.steps = append(j.steps, step)
	}
	return j.write()
}

// fail decides that those of the tasks that are pending are to be undone.
func (j *journal) fail(tasks []string) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	changed := false
	for _, task := range tasks {
		if i := j.index(task); i >= 0 && !j.steps[i].Undoing {
			j.steps[i].Undoing, changed = true, true
		}
	}
	if !changed {
		return nil
	}
	return j.write()
}

// forget drops the tasks: their saga succeeded, or they have been undone.
func (j *journal) forget(tasks ...string) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	before := len(j.steps)
	j.steps = slices.DeleteFunc(j.steps, func(p pending) bool { return slices.Contains(tasks, p.Task) })
	if len(j.steps) == before {
		return nil
	}
	return j.write()
}

// undo runs the undo commands of the failed sagas, last step first. A step that
// cannot be undone stays in the journal, and so does everything it needs:
// undoing those under it would leave it standing on nothing. Those in stuck are
// left alone, and the result adds to them the ones that could not be undone.
func (j *journal) undo(ctx context.Context, store cache, options Options, stuck map[string]bool, report func(Result)) (map[string]bool, error) {
	held := map[string]string{} // task to the one that keeps it from being undone
	for _, step := range slices.Backward(slices.Clone(j.steps)) {
		if !step.Undoing {
			continue
		}
		if ctx.Err() != nil {
			break
		}
		by, blocked := held[step.Task]
		if !blocked && !stuck[step.Task] {
			// The effect is about to go, so it must not count as cached.
			if err := store.store("effects", digest([]byte(step.Task)), effect{}); err != nil {
				return stuck, err
			}
			result := undoStep(ctx, options, step)
			report(result)
			if result.Status == Undone {
				if err := j.forget(step.Task); err != nil {
					return stuck, err
				}
				continue
			}
			by = step.Task
		} else if !blocked {
			by = step.Task
		}
		stuck[step.Task] = true
		for _, need := range step.Needs {
			held[need] = by
		}
	}
	return stuck, nil
}

func undoStep(ctx context.Context, options Options, step pending) Result {
	result := Result{Task: step.Task, Status: UndoFailed, Reason: "kept for the next run"}
	start := time.Now()
	var output bytes.Buffer
	for result.Attempts <= step.Retries && ctx.Err() == nil {
		if result.Attempts > 0 && backoff.Sleep(ctx,
			backoff.Delay(result.Attempts, options.Backoff, options.MaxBackoff)) != nil {
			break
		}
		result.Attempts++
		err := shell(ctx, options.Dir, step.Undo, &output)
		if err == nil {
			result.Status, result.Reason = Undone, ""
			break
		}
		fmt.Fprintf(&output, "undo attempt %d: %v\n", result.Attempts, err)
	}
	result.Duration, result.Output = time.Since(start), output.String()
	return result
}
