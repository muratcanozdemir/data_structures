package translog

import (
	"context"
	"encoding/json"
	"errors"
	"mime"
	"net/http"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/jsonhttp"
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

// call is jsonhttp.Call for a log or witness. It returns the status even with
// an error, and decodes a conflict's body too.
func call(ctx context.Context, client *http.Client, method, url string, in, out any) (int, error) {
	err := jsonhttp.Call(ctx, client, method, url, in, out, maxBody)
	var refused *jsonhttp.Error
	switch {
	case err == nil:
		return http.StatusOK, nil
	case !errors.As(err, &refused):
		return 0, err
	case refused.Code == http.StatusConflict:
		if bad := json.Unmarshal(refused.Body, out); bad != nil {
			return refused.Code, bad
		}
	}
	return refused.Code, err
}
