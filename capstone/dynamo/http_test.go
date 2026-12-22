package dynamo

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

// A client reads, writes, deletes and counts over HTTP, and carries the context
// of what it read back with its next write.
func TestClientAPI(t *testing.T) {
	nw := start(t)
	base := "http://" + nw.nodes["n1"].config.Nodes["n1"]
	call := func(method, path, context, body string) (int, string, string) {
		t.Helper()
		request, err := http.NewRequest(method, base+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if context != "" {
			request.Header.Set(contextHeader, context)
		}
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		data, err := io.ReadAll(response.Body)
		if err != nil {
			t.Fatal(err)
		}
		return response.StatusCode, strings.TrimSpace(string(data)), response.Header.Get(contextHeader)
	}
	expect := func(method, path, context, body string, status int, answer string) string {
		t.Helper()
		got, text, next := call(method, path, context, body)
		if got != status || answer != "" && text != answer {
			t.Fatalf("%s %s: %d %q, not %d %q", method, path, got, text, status, answer)
		}
		return next
	}
	expect("GET", "/kv/a/b", "", "", http.StatusNotFound, "")
	expect("PUT", "/kv/a/b", "", "one", http.StatusNoContent, "")
	context := expect("GET", "/kv/a/b", "", "", http.StatusOK, `{"values":["b25l"]}`)
	context = expect("PUT", "/kv/a/b", context, "two", http.StatusNoContent, "")
	expect("GET", "/kv/a/b", "", "", http.StatusOK, `{"values":["dHdv"]}`)
	expect("DELETE", "/kv/a/b", context, "", http.StatusNoContent, "")
	expect("GET", "/kv/a/b", "", "", http.StatusNotFound, "")
	expect("PUT", "/kv/a/b", "%%%", "x", http.StatusBadRequest, "")
	expect("PUT", "/kv/a/b", "", strings.Repeat("x", maxValue+1), http.StatusRequestEntityTooLarge, "")
	expect("POST", "/counter/n", "", "5", http.StatusOK, `{"counter":5}`)
	expect("POST", "/counter/n", "", "-2", http.StatusOK, `{"counter":3}`)
	expect("GET", "/counter/n", "", "", http.StatusOK, `{"counter":3}`)
	expect("POST", "/counter/n", "", "many", http.StatusBadRequest, "")
	expect("POST", "/internal/fetch", "", "rubbish", http.StatusBadRequest, "")
}
