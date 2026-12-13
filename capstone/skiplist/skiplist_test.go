package skiplist

import (
	"math/rand/v2"
	"slices"
	"strconv"
	"testing"
)

// The levels are random, but what the list holds must match a map.
func TestAgainstMap(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	l := New[int]()
	want := map[string]int{}
	for i := range 5000 {
		key := strconv.Itoa(rng.IntN(1000))
		l.Set(key, i)
		want[key] = i
		probe := strconv.Itoa(rng.IntN(1500))
		got, ok := l.Get(probe)
		if value, present := want[probe]; ok != present || got != value {
			t.Fatalf("get %s: %d %v", probe, got, ok)
		}
		if l.Len() != len(want) {
			t.Fatalf("length %d, want %d", l.Len(), len(want))
		}
	}
	var keys []string
	for key := range want {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	for _, from := range []string{"", "5", "500", "999", "a"} {
		start, _ := slices.BinarySearch(keys, from)
		var got []string
		l.Ascend(from, func(key string, value int) bool {
			if value != want[key] {
				t.Errorf("%s = %d, want %d", key, value, want[key])
			}
			got = append(got, key)
			return true
		})
		if !slices.Equal(got, keys[start:]) {
			t.Errorf("from %q: %d keys, want %d", from, len(got), len(keys)-start)
		}
	}
	visited := 0
	l.Ascend("", func(string, int) bool { visited++; return visited < 3 })
	if visited != 3 {
		t.Errorf("visited %d after being told to stop", visited)
	}
}
