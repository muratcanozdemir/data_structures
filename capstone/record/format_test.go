package record

import (
	"bytes"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"os"
	"slices"
	"testing"
)

// No flipped bit goes unnoticed, wherever it is, the last record included.
func TestEveryFlippedBit(t *testing.T) {
	path, data := filled(t)
	for bit := range len(data) * 8 {
		bad := slices.Clone(data)
		bad[bit/8] ^= 1 << (bit % 8)
		os.WriteFile(path, bad, 0o600)
		if _, records, err := Open(path); !errors.Is(err, ErrCorrupt) {
			t.Fatalf("byte %d, bit %d: %q, %v", bit/8, bit%8, records, err)
		}
		if after, _ := os.ReadFile(path); !bytes.Equal(after, bad) {
			t.Fatalf("byte %d, bit %d: the damaged log was changed", bit/8, bit%8)
		}
	}
}

// A write cut short can also leave zeros where its end was to go.
func TestTornWithZeros(t *testing.T) {
	path, data := filled(t)
	last := len(data) - overhead - len(written[2])
	for kept := last; kept < len(data); kept++ {
		torn := append(slices.Clone(data[:kept]), make([]byte, len(data)-kept)...)
		os.WriteFile(path, torn, 0o600)
		log, records := open(t, path)
		log.Close()
		if !same(records, written[:2]) {
			t.Fatalf("zeros from %d: %q", kept, records)
		}
	}
}

// old frames a payload as logs did before.
func old(payload []byte) []byte {
	out := binary.BigEndian.AppendUint32(nil, uint32(len(payload)))
	out = binary.BigEndian.AppendUint32(out, crc32.ChecksumIEEE(payload))
	return append(out, payload...)
}

func TestOldLogsAreConverted(t *testing.T) {
	path, data := filled(t)
	var before []byte
	for _, r := range written {
		before = append(before, old(r)...)
	}
	for name, file := range map[string][]byte{
		"whole":      before,
		"torn":       append(slices.Clone(before), old([]byte("never finished"))[:11]...),
		"one, short": old([]byte("x")),
	} {
		os.WriteFile(path, file, 0o600)
		log, records := open(t, path)
		log.Close()
		want := written
		if name == "one, short" {
			want = [][]byte{[]byte("x")}
		} else if after, _ := os.ReadFile(path); !bytes.Equal(after, data) {
			t.Errorf("%s: not rewritten in the new format", name)
		}
		if !same(records, want) {
			t.Errorf("%s: %q", name, records)
		}
	}
	// Damage before the end of an old log is still refused.
	before[8] ^= 1
	os.WriteFile(path, before, 0o600)
	if _, _, err := Open(path); !errors.Is(err, ErrCorrupt) {
		t.Errorf("a damaged old log: %v", err)
	}
}

func TestSealed(t *testing.T) {
	content := []byte(`{"some":"state"}`)
	sealed := Seal(content)
	if got, err := Unseal(sealed); err != nil || !bytes.Equal(got, content) {
		t.Fatal(got, err)
	}
	for bit := range len(sealed) * 8 {
		bad := slices.Clone(sealed)
		bad[bit/8] ^= 1 << (bit % 8)
		if _, err := Unseal(bad); !errors.Is(err, ErrCorrupt) {
			t.Fatalf("byte %d, bit %d: %v", bit/8, bit%8, err)
		}
	}
	// A file from before is passed on as it is.
	if got, err := Unseal(content); err != nil || !bytes.Equal(got, content) {
		t.Error(got, err)
	}
}
