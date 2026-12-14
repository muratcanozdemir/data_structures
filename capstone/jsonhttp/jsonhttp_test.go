package jsonhttp

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestCall(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if len(body) > 0 && r.Header.Get("Content-Type") != "application/json" {
			http.Error(w, "no content type", http.StatusUnsupportedMediaType)
			return
		}
		switch r.URL.Path {
		case "/echo":
			w.Write(body)
		case "/conflict":
			w.WriteHeader(http.StatusConflict)
			io.WriteString(w, `{"size":7}`)
		}
	}))
	defer server.Close()
	ctx := context.Background()

	var out map[string]int
	if err := Call(ctx, nil, http.MethodPost, server.URL+"/echo", map[string]int{"a": 1}, &out, 1024); err != nil || out["a"] != 1 {
		t.Errorf("echo: %v, %v", out, err)
	}
	if err := Call(ctx, nil, http.MethodPost, server.URL+"/echo", 1, nil, 0); err != nil {
		t.Errorf("no answer wanted: %v", err)
	}
	if err := Call(ctx, nil, http.MethodPost, server.URL+"/echo", "a long answer", new(string), 4); err == nil {
		t.Error("an answer past the limit was accepted")
	}

	var refused *Error
	err := Call(ctx, nil, http.MethodGet, server.URL+"/conflict", nil, &out, 0)
	if !errors.As(err, &refused) || refused.Code != http.StatusConflict || string(refused.Body) != `{"size":7}` {
		t.Errorf("conflict: %v", err)
	}
}
