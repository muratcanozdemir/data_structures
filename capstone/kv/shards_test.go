package kv

import (
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"testing"
	"time"
)

// The membership endpoints: asking, refusing what is not a shard or a change,
// and adding a learner, which then shows in the answer.
func TestMembershipEndpoints(t *testing.T) {
	c := newTestCluster(t)
	client := &http.Client{Timeout: 3 * time.Second}
	url := func(id, path string) string { return "http://" + c.config.Nodes[id] + path }
	status := func(method, address string) (int, []byte) {
		t.Helper()
		request, _ := http.NewRequest(method, address, nil)
		response, err := client.Do(request)
		if err != nil {
			return 0, nil
		}
		defer response.Body.Close()
		data, _ := io.ReadAll(response.Body)
		return response.StatusCode, data
	}
	for _, path := range []string{"/shards/none", "/shards/none/add/n1"} {
		method := http.MethodGet
		if path != "/shards/none" {
			method = http.MethodPost
		}
		if code, _ := status(method, url("n1", path)); code != http.StatusNotFound {
			t.Errorf("%s %s: %d", method, path, code)
		}
	}
	if code, _ := status(http.MethodPost, url("n1", "/shards/s1/frobnicate/n4")); code != http.StatusNotFound {
		t.Errorf("an unknown change: %d", code)
	}
	var members struct {
		Voters, Learners []string
		Leader           string
	}
	deadline := time.Now().Add(20 * time.Second)
	for {
		code, data := status(http.MethodGet, url("n1", "/shards/s1"))
		if code == http.StatusOK && json.Unmarshal(data, &members) == nil && len(members.Voters) == 3 && members.Leader != "" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no membership with a leader: %d %s", code, data)
		}
		time.Sleep(50 * time.Millisecond)
	}
	// Add a learner, asking any node: a follower or an outsider redirects.
	for {
		code, data := status(http.MethodPost, url("n4", "/shards/s1/add/n4"))
		if code == http.StatusNoContent {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("add never succeeded: %d %s", code, data)
		}
		time.Sleep(50 * time.Millisecond)
	}
	for {
		_, data := status(http.MethodGet, url("n1", "/shards/s1"))
		json.Unmarshal(data, &members)
		if slices.Contains(members.Learners, "n4") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the learner never showed: %s", data)
		}
		time.Sleep(50 * time.Millisecond)
	}
}
