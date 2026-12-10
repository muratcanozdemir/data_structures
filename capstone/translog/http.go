package translog

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"
)

const maxBody = 1 << 20

func newClient() *http.Client { return &http.Client{Timeout: 5 * time.Second} }

// readJSON insists on the content type, which a page of another origin cannot
// send without being allowed to.
func readJSON(w http.ResponseWriter, r *http.Request, into any) bool {
	kind, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if kind != "application/json" {
		http.Error(w, "send application/json", http.StatusUnsupportedMediaType)
		return false
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody)).Decode(into); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return false
	}
	return true
}

func reply(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(value)
}

// call sends in as JSON, if given, and reads the answer into out. It returns
// the status even with an error, and decodes a conflict's body too.
func call(ctx context.Context, client *http.Client, method, url string, in, out any) (int, error) {
	var body io.Reader
	if in != nil {
		data, err := json.Marshal(in)
		if err != nil {
			return 0, err
		}
		body = bytes.NewReader(data)
	}
	request, err := http.NewRequestWithContext(ctx, method, url, body)
	if err != nil {
		return 0, err
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := client.Do(request)
	if err != nil {
		return 0, err
	}
	defer response.Body.Close()
	limited := io.LimitReader(response.Body, maxBody)
	if status := response.StatusCode; status == http.StatusOK || status == http.StatusConflict {
		if err := json.NewDecoder(limited).Decode(out); err != nil {
			return status, err
		}
		if status == http.StatusOK {
			return status, nil
		}
		return status, fmt.Errorf("%s: %s", url, response.Status)
	}
	text, _ := io.ReadAll(limited)
	return response.StatusCode, fmt.Errorf("%s: %s: %s", url, response.Status, strings.TrimSpace(string(text)))
}
