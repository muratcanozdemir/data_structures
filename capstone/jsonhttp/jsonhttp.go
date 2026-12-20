// Package jsonhttp makes and answers HTTP requests whose bodies are JSON.
package jsonhttp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/muratcanozdemir/data_structures/capstone/telemetry"
)

const maxError = 64 << 10

// plain is the default client, with its requests counted and traced.
var plain = &http.Client{Transport: telemetry.Transport(nil)}

// Error is an answer whose status is not a success. Body is what came with it,
// cut off at 64 KiB.
type Error struct {
	URL    string
	Code   int
	Status string
	Body   []byte
}

func (e *Error) Error() string {
	return fmt.Sprintf("%s: %s: %s", e.URL, e.Status, strings.TrimSpace(string(e.Body)))
}

// Call sends in as JSON, if it is not nil, and reads the answer into out, if it
// is not nil. An answer outside 2xx is an *Error. At most limit bytes of an
// answer are read; zero means all of it. A nil client means the default one.
func Call(ctx context.Context, client *http.Client, method, url string, in, out any, limit int64) error {
	var body io.Reader
	if in != nil {
		data, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(data)
	}
	request, err := http.NewRequestWithContext(ctx, method, url, body)
	if err != nil {
		return err
	}
	if in != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	if client == nil {
		client = plain
	}
	response, err := client.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode/100 != 2 {
		text, _ := io.ReadAll(io.LimitReader(response.Body, maxError))
		return &Error{url, response.StatusCode, response.Status, text}
	}
	if out == nil {
		return nil
	}
	answer := io.Reader(response.Body)
	if limit > 0 {
		answer = io.LimitReader(answer, limit)
	}
	return json.NewDecoder(answer).Decode(out)
}
