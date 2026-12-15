package jsonhttp

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRead(t *testing.T) {
	for name, test := range map[string]struct {
		kind, body string
		status     int
	}{
		"json":           {"application/json", `{"a":1}`, http.StatusOK},
		"with a charset": {"application/json; charset=utf-8", `{"a":1}`, http.StatusOK},
		"a form's type":  {"text/plain", `{"a":1}`, http.StatusUnsupportedMediaType},
		"no type":        {"", `{"a":1}`, http.StatusUnsupportedMediaType},
		"not json":       {"application/json", `{`, http.StatusBadRequest},
		"over the limit": {"application/json", `{"a":100000000}`, http.StatusBadRequest},
	} {
		request := httptest.NewRequest("POST", "/", strings.NewReader(test.body))
		request.Header.Set("Content-Type", test.kind)
		answer := httptest.NewRecorder()
		var into map[string]int
		if ok := Read(answer, request, &into, 10); ok != (test.status == http.StatusOK) || answer.Code != test.status {
			t.Errorf("%s: %v, %d, want %d", name, ok, answer.Code, test.status)
		}
	}
}

func TestReply(t *testing.T) {
	answer := httptest.NewRecorder()
	ReplyStatus(answer, http.StatusConflict, []int{1})
	if answer.Code != http.StatusConflict || answer.Body.String() != "[1]\n" ||
		answer.Header().Get("Content-Type") != "application/json" {
		t.Errorf("%d %q %v", answer.Code, answer.Body, answer.Header())
	}
}
