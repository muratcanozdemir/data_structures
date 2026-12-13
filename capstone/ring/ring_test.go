package ring

import (
	"slices"
	"strconv"
	"testing"
)

const keys = 10_000

func key(i int) string { return "key" + strconv.Itoa(i) }

func TestSpreadAndRepeatable(t *testing.T) {
	shards := []string{"a", "b", "c", "d", "e"}
	r := New(shards, 100)
	reversed := slices.Clone(shards)
	slices.Reverse(reversed)
	other := New(reversed, 100)
	held := map[string]int{}
	for i := range keys {
		owner := r.Shard(key(i))
		held[owner]++
		if got := other.Shard(key(i)); got != owner {
			t.Fatalf("%s: %s or %s, by the order the shards were listed", key(i), owner, got)
		}
	}
	for _, s := range shards {
		if held[s] < keys/10 || held[s] > keys*3/10 {
			t.Errorf("%s holds %d of %d keys", s, held[s], keys)
		}
	}
}

// The point of consistent hashing: a new shard takes its share and no other key
// moves.
func TestAddingAShardMovesKeysOnlyToIt(t *testing.T) {
	before := New([]string{"a", "b", "c", "d"}, 100)
	after := New([]string{"a", "b", "c", "d", "e"}, 100)
	moved := 0
	for i := range keys {
		switch now := after.Shard(key(i)); now {
		case before.Shard(key(i)):
		case "e":
			moved++
		default:
			t.Fatalf("%s moved to the old shard %s", key(i), now)
		}
	}
	if moved < keys/10 || moved > keys*3/10 {
		t.Errorf("%d of %d keys moved to the fifth shard", moved, keys)
	}
}

func TestSuccessors(t *testing.T) {
	shards := []string{"a", "b", "c"}
	r := New(shards, 50)
	for i := range 100 {
		got := r.Successors(key(i))
		if got[0] != r.Shard(key(i)) {
			t.Fatalf("%s: starts at %s, not its owner", key(i), got[0])
		}
		slices.Sort(got)
		if !slices.Equal(got, shards) {
			t.Fatalf("%s: %v", key(i), got)
		}
	}
	empty := New(nil, 100)
	if empty.Shard("k") != "" || empty.Successors("k") != nil {
		t.Error("an empty ring named a shard")
	}
}
