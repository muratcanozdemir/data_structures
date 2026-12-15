package jsonhttp

import (
	"encoding/json"
	"mime"
	"net/http"
)

// Read decodes a request body of at most limit bytes into into. The request
// must say it is JSON, which another site's page cannot make a browser send
// without asking first. If Read reports false it has already answered.
func Read(w http.ResponseWriter, r *http.Request, into any, limit int64) bool {
	kind, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if kind != "application/json" {
		http.Error(w, "send application/json", http.StatusUnsupportedMediaType)
		return false
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit)).Decode(into); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return false
	}
	return true
}

// Reply answers with value as JSON.
func Reply(w http.ResponseWriter, value any) { ReplyStatus(w, http.StatusOK, value) }

// ReplyStatus answers with a status and value as JSON.
func ReplyStatus(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(value)
}
