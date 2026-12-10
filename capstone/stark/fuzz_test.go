package stark

import (
	"encoding/json"
	"reflect"
	"testing"
)

// Whatever arrives, Verify must answer without crashing, and must not accept it.
func FuzzVerifyBytes(f *testing.F) {
	for _, seed := range []string{`{}`, `null`, `{"queries":[{}]}`, `{"layers":[],"queries":[],"nonce":1}`,
		`{"final":{"a":18446744073709551615,"b":0}}`} {
		f.Add([]byte(seed))
	}
	air := Preimage(16, 1)
	f.Fuzz(func(t *testing.T, data []byte) {
		var proof Proof
		if json.Unmarshal(data, &proof) != nil {
			return
		}
		if Verify(air, 16, &proof) == nil {
			t.Fatal("accepted")
		}
	})
}

// numbers are all the numbers and bytes a value is made of.
func numbers(v reflect.Value, out *[]reflect.Value) {
	switch v.Kind() {
	case reflect.Pointer:
		numbers(v.Elem(), out)
	case reflect.Struct:
		for i := range v.NumField() {
			numbers(v.Field(i), out)
		}
	case reflect.Slice, reflect.Array:
		for i := range v.Len() {
			numbers(v.Index(i), out)
		}
	default:
		*out = append(*out, v)
	}
}

// Change any one number or byte of a good proof, and it must be refused.
func FuzzDamagedProof(f *testing.F) {
	trace, result := PreimageTrace(7, 16)
	air := Preimage(16, result)
	proof, err := Prove(air, trace)
	if err != nil {
		f.Fatal(err)
	}
	var places []reflect.Value
	numbers(reflect.ValueOf(proof), &places)
	for i := range 64 {
		f.Add(uint(i*len(places)/64), uint64(1))
	}
	f.Fuzz(func(t *testing.T, place uint, change uint64) {
		v := places[place%uint(len(places))]
		old := v.Uint()
		v.SetUint(old ^ change) // truncated to the size of the field
		defer v.SetUint(old)
		if v.Uint() != old && Verify(air, 16, proof) == nil {
			t.Fatalf("accepted with %d for %d in place %d", v.Uint(), old, place%uint(len(places)))
		}
	})
}
