package translog

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/muratcanozdemir/data_structures/capstone/jsonhttp"
	"github.com/muratcanozdemir/data_structures/capstone/telemetry"
)

const maxBody = 1 << 20

func newClient() *http.Client {
	return &http.Client{Timeout: 5 * time.Second, Transport: telemetry.Transport(nil)}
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
