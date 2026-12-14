package stream

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
)

type checkpoint struct {
	Spec  string `json:"spec"`
	State state  `json:"state"`
}

var errNoCheckpoint = errors.New("stream: no checkpoint")

// restore starts from the checkpoint, or from the beginning if there has never
// been one. Any other failure to read it is an error: starting over would be
// wrong once the input has been trimmed.
func (j *Job) restore(ctx context.Context) error {
	saved := checkpoint{Spec: j.spec, State: state{Offsets: make([]uint64, j.config.Partitions)}}
	for range j.config.Partitions {
		saved.State.Latest = append(saved.State.Latest, -1)
	}
	data, err := j.checkpointObject(ctx, http.MethodGet, nil)
	switch {
	case errors.Is(err, errNoCheckpoint):
	case err != nil:
		return err
	default:
		saved = checkpoint{}
		if err := json.Unmarshal(data, &saved); err != nil {
			return fmt.Errorf("stream: unreadable checkpoint: %w", err)
		}
		if saved.Spec != j.spec {
			return errors.New("stream: the checkpoint is of a job with other settings; rename this one")
		}
		if len(saved.State.Offsets) != j.config.Partitions || len(saved.State.Latest) != j.config.Partitions {
			return errors.New("stream: the checkpoint does not fit the partitions")
		}
	}
	j.windows = newWindows(j.config.Size, j.config.Slide, j.config.Lateness, saved.State)
	return nil
}

func (j *Job) save(ctx context.Context) error {
	data, err := json.Marshal(checkpoint{j.spec, j.windows.checkpoint()})
	if err != nil {
		return err
	}
	_, err = j.checkpointObject(ctx, http.MethodPut, data)
	return err
}

// checkpointObject reads or writes the checkpoint object.
func (j *Job) checkpointObject(ctx context.Context, method string, data []byte) ([]byte, error) {
	address := "http://" + j.config.Stores[j.object%len(j.config.Stores)] +
		"/objects/checkpoints/" + url.PathEscape(j.config.Name)
	request, err := http.NewRequestWithContext(ctx, method, address, bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	response, err := j.client.Do(request)
	if err != nil {
		j.object++
		return nil, err
	}
	defer response.Body.Close()
	switch {
	case method == http.MethodGet && response.StatusCode == http.StatusNotFound:
		return nil, errNoCheckpoint
	case response.StatusCode/100 != 2:
		j.object++
		return nil, fmt.Errorf("stream: checkpoint: %s", response.Status)
	}
	answer, err := io.ReadAll(response.Body)
	if err != nil {
		j.object++
	}
	return answer, err
}
