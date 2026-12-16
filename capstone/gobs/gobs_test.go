package gobs

import (
	"reflect"
	"testing"
)

type sample struct {
	Name  string
	Items []int
}

func TestRoundTrip(t *testing.T) {
	in := sample{"a", []int{1, 2, 3}}
	data, err := Encode(in)
	if err != nil {
		t.Fatal(err)
	}
	var out sample
	if err := Decode(data, &out); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(in, out) {
		t.Fatalf("got %+v, want %+v", out, in)
	}
}

func TestErrors(t *testing.T) {
	if data, err := Encode(make(chan int)); err == nil || data != nil {
		t.Fatalf("encoding a channel: %v, %v", data, err)
	}
	var out sample
	if err := Decode([]byte("not gob"), &out); err == nil {
		t.Fatal("decoding garbage succeeded")
	}
}

func FuzzDecode(f *testing.F) {
	seed, _ := Encode(sample{"a", []int{1}})
	f.Add(seed)
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, data []byte) {
		var out sample
		_ = Decode(data, &out) // must not panic
	})
}
