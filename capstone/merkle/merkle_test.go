package merkle

import (
	"crypto/sha256"
	"errors"
	"maps"
	"slices"
	"strconv"
	"testing"
)

func digests(n int) map[string]Hash {
	out := map[string]Hash{}
	for i := range n {
		out["key"+strconv.Itoa(i)] = sha256.Sum256([]byte{byte(i)})
	}
	return out
}

// diff compares two trees and counts the calls and hashes it took.
func diff(t *testing.T, a, b *Tree) (buckets []int, calls, sent int) {
	t.Helper()
	buckets, err := a.Diff(func(nodes []int) ([]Hash, error) {
		calls++
		sent += len(nodes)
		var out []Hash
		for _, n := range nodes {
			out = append(out, b[n])
		}
		return out, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return buckets, calls, sent
}

func TestEqualSetsNeedOneHash(t *testing.T) {
	got, calls, sent := diff(t, Build(digests(1000)), Build(digests(1000)))
	if got != nil || calls != 1 || sent != 1 {
		t.Errorf("%v after %d calls with %d hashes", got, calls, sent)
	}
}

func TestFindsTheBucketsThatDiffer(t *testing.T) {
	mine, theirs := digests(1000), digests(1000)
	theirs["key1"] = Hash{1}                     // changed
	delete(theirs, "key2")                       // missing
	theirs["new"] = sha256.Sum256([]byte("new")) // added
	want := []int{Bucket("key1"), Bucket("key2"), Bucket("new")}
	slices.Sort(want)
	want = slices.Compact(want)
	got, calls, sent := diff(t, Build(mine), Build(theirs))
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Errorf("buckets %v, want %v", got, want)
	}
	// Nine levels, and only the paths to what differs.
	if calls != 9 || sent > 1+2*8*len(want) {
		t.Errorf("%d calls with %d hashes", calls, sent)
	}
}

// The hashes must not depend on the order a map happens to be read in.
func TestBuildIsRepeatable(t *testing.T) {
	d := digests(1000)
	if *Build(d) != *Build(maps.Clone(d)) {
		t.Error("the same set gave two trees")
	}
}

func TestBadRemote(t *testing.T) {
	tree := Build(digests(10))
	failed := errors.New("gone")
	if _, err := tree.Diff(func([]int) ([]Hash, error) { return nil, failed }); !errors.Is(err, failed) {
		t.Errorf("error %v", err)
	}
	// Too few hashes back are not an invitation to read past the end.
	if got, err := tree.Diff(func([]int) ([]Hash, error) { return nil, nil }); got != nil || err != nil {
		t.Errorf("%v %v", got, err)
	}
}
